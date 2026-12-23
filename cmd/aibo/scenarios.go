//go:build memprof

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/egoist/mygo"
)

// coldStart is the phase that started the cold start scenario, marked as
// the profiler started.
var coldStart *memprof.Phase

// markColdStart checks the scenarios asked for and starts the cold start
// scenario; a list it cannot read ends aibo before the window opens.
func markColdStart(s *memprof.Session) {
	v := os.Getenv(scenarioEnv)
	if v == "" || s == nil {
		return
	}
	if _, err := memprof.ParseScenarios(v); err != nil {
		log.Print("memory scenarios: ", err)
		s.Stop()
		os.Exit(2)
	}
	if p, err := s.Sampler.Mark(memprof.PhaseStart, memprof.ScenarioColdStart, ""); err == nil {
		coldStart = &p
	}
}

// runScenarios runs the memory scenarios once the window shows, then
// quits. It runs on the main thread, and returns at once.
func (a *app) runScenarios(p *memprof.Session) {
	if finishProbe(a, p) {
		return
	}
	if p == nil {
		log.Print("memory scenarios: set " + memprof.EnvDir + " too")
		return
	}
	names, _ := memprof.ParseScenarios(os.Getenv(scenarioEnv))
	go func() {
		rep := memprof.ScenarioRun{Sampler: p.Sampler, Driver: shellDriver{a}, Names: names, GCPolicy: scenarioGC(),
			Params: memprof.DefaultScenarioParams, Build: p.Build, ColdStart: coldStart}.Run(context.Background())
		for _, r := range rep.Results {
			log.Printf("memory scenario %s: %s %s", r.Name, r.Status, r.Error)
		}
		mygo.RunOnMain(func() {
			a.quitting.Store(true)
			mygo.App.Quit()
		})
	}()
}

// shellDriver does the scenarios through the main window, as the user
// would, and watches the workbench to know when each step is done.
type shellDriver struct{ a *app }

func (d shellDriver) HasSession(id string) bool {
	_, ok := d.a.wb.Session(id)
	return ok
}

func (d shellDriver) Open(ctx context.Context, id string) error {
	mygo.RunOnMain(func() {
		d.a.sh.Open(id)
		if w := d.a.win.Load(); w != nil {
			w.Invalidate()
		}
	})
	return waitUntil(ctx, "the window to show "+id, func() (bool, error) { return d.a.wb.Showing(id), nil })
}

func (d shellDriver) Stream(ctx context.Context, id string) error {
	if err := d.a.wb.Send(id, "memprof: stream"); err != nil {
		return err
	}
	p := memprof.DefaultScenarioParams
	want := p.StreamChunks * p.StreamChunkBytes
	return waitUntil(ctx, "the whole reply", func() (bool, error) {
		st := d.a.wb.Status(id)
		if st.Running {
			return false, nil
		}
		if st.Error != nil {
			return false, st.Error
		}
		msgs, err := d.a.wb.Messages(id)
		if err != nil || len(msgs) == 0 {
			return false, err
		}
		last := msgs[len(msgs)-1]
		return last.Kind == model.AgentReply && last.State == model.Done && len(last.Text) == want, nil
	})
}

// waitUntil polls cond until it holds, fails, or ctx ends.
func waitUntil(ctx context.Context, what string, cond func() (bool, error)) error {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		ok, err := cond()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for %s: %w", what, ctx.Err())
		case <-t.C:
		}
	}
}
