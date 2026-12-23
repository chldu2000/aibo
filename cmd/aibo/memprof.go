package main

import (
	"log"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo"
)

// profiledBench is the workbench the memory profiler counts, nil while
// none is open.
var profiledBench atomic.Pointer[workbench.Workbench]

// Set only by the isolated retention probe, before opening the workbench.
var probeNow func() time.Time

var workbenchColumns = []memprof.Column{
	{Name: "wb_sessions_loaded", Unit: memprof.UnitCount},
	{Name: "wb_messages", Unit: memprof.UnitCount},
	{Name: "wb_content_bytes", Unit: memprof.UnitBytes},
	{Name: "wb_active_agents", Unit: memprof.UnitCount},
	{Name: "wb_running_turns", Unit: memprof.UnitCount},
	{Name: "wb_text_bytes", Unit: memprof.UnitBytes},
	{Name: "wb_thinking_bytes", Unit: memprof.UnitBytes},
	{Name: "wb_tool_input_bytes", Unit: memprof.UnitBytes},
	{Name: "wb_tool_output_bytes", Unit: memprof.UnitBytes},
	{Name: "wb_raw_bytes", Unit: memprof.UnitBytes},
}

// workbenchProbe samples the workbench's counts (workbench.MemoryStats).
var workbenchProbe = memprof.FuncProbe{
	Cols: workbenchColumns,
	Fn: func(dst []string) {
		wb := profiledBench.Load()
		if wb == nil {
			return
		}
		writeWorkbenchStats(dst, wb.MemoryStats())
	},
}

func writeWorkbenchStats(dst []string, s workbench.MemoryStats) {
	for i, v := range [...]int64{
		int64(s.LoadedSessions), int64(s.Messages), s.ContentBytes, int64(s.ActiveAgents), int64(s.RunningTurns),
		s.TextBytes, s.ThinkingBytes, s.ToolInputBytes, s.ToolOutputBytes, s.RawBytes,
	} {
		if !s.ContentTracked && workbenchColumns[i].Unit == memprof.UnitBytes {
			dst[i] = "" // not measured: unknown, not zero
			continue
		}
		dst[i] = strconv.FormatInt(v, 10)
	}
}

// startProfiling starts the memory profiler when the environment asks
// for it (docs/memory-profiling.md); a profiling build may listen too. A
// configuration that cannot be honored ends aibo: a developer asked for
// it, and a run without the data would mislead.
func startProfiling() *memprof.Session {
	extra := map[string]string{}
	if s := os.Getenv(scenarioEnv); s != "" && profilingBuild {
		extra["scenario_set"] = memprof.ScenarioSetVersion
		extra["gc_policy"] = scenarioGC()
	}
	s, err := memprof.Launch(memprof.LaunchOptions{
		Listen: profilingBuild,
		Probes: []memprof.Probe{workbenchProbe},
		Extra:  extra,
		Quit: func() {
			mygo.RunOnMain(func() { mygo.App.Quit() })
		},
		OnError: func(err error) { log.Print(err) },
	})
	if err != nil {
		log.Print("memory profiling: ", err)
		os.Exit(2)
	}
	if s != nil {
		// The Agents' processes are those the adapters say they start;
		// nothing else aibo starts is counted. Only while sampling: an
		// ordinary launch sets no observer.
		agent.ObserveProcesses(func(kind agent.Kind, pid int) { s.Agents.Register(string(kind), pid) })
	}
	markColdStart(s)
	return s
}

// stopProfiling stops observing the Agents' processes, then the profiler.
func stopProfiling(s *memprof.Session) error {
	if s == nil {
		return nil
	}
	agent.ObserveProcesses(nil)
	return s.Stop()
}
