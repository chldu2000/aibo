//go:build memprof

// The profiling build of aibo: go build -tags memprof ./cmd/aibo, which
// scripts/memprof.ps1 does. With AIBO_MEMPROF_ADDR set it serves heap
// profiles, phases and snapshots on the loopback (package memprof), and
// with AIBO_MEMPROF_SCENARIO it runs the memory scenarios on the data
// `aibo-memprof seed` wrote. A normal build has neither.

package main

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/memprof"
)

const profilingBuild = true

// scenarioEnv names the scenarios to run: "all", or names separated by
// commas (memprof.ScenarioNames). Cold start always runs: it is the
// launch itself.
const scenarioEnv = "AIBO_MEMPROF_SCENARIO"

// scenarioGCEnv is the scenarios' GC policy: memprof.GCSnapshot (the
// default) or memprof.GCNone.
const scenarioGCEnv = "AIBO_MEMPROF_GC"

func scenarioGC() string {
	if v := os.Getenv(scenarioGCEnv); v == memprof.GCNone {
		return v
	}
	return memprof.GCSnapshot
}

// isolatedProfile is set for a profiling run on a data directory of its
// own: it may run beside the user's aibo, as it shares nothing with it.
func isolatedProfile() bool {
	return os.Getenv(memprof.EnvDir) != "" && os.Getenv("AIBO_DATA_DIR") != ""
}

// scenarioAgents is the fake Agent alone, streaming the scenario's reply,
// when the scenarios run.
func scenarioAgents() []agent.Agent {
	if os.Getenv(scenarioEnv) == "" {
		return nil
	}
	return []agent.Agent{fake.New(streamReply(memprof.DefaultScenarioParams))}
}

// streamReply answers every turn with the streaming scenario's reply: the
// same chunks, at the same pace, every run.
func streamReply(p memprof.ScenarioParams) fake.Responder {
	return func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		chunk := strings.Repeat("x", p.StreamChunkBytes)
		for range p.StreamChunks {
			emit(agent.ReplyDelta{ReplyID: "memprof", Text: chunk})
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(p.StreamDelayMS) * time.Millisecond):
			}
		}
		emit(agent.ReplyDone{ReplyID: "memprof"})
	}
}
