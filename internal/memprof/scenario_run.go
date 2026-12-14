package memprof

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ScenarioDriver does to the app what the scenarios do, and says when it
// is done by what can be seen of the app: each call returns once the
// operation's result shows, or fails when ctx ends first.
type ScenarioDriver interface {
	// HasSession says whether the fixed data has the session.
	HasSession(id string) bool
	// Open shows the session in the window, its messages loaded.
	Open(ctx context.Context, id string) error
	// Stream sends a message in the session and waits for the Agent's
	// whole reply.
	Stream(ctx context.Context, id string) error
}

// ErrUnknownScenario is returned for a scenario name not in ScenarioNames.
var ErrUnknownScenario = errors.New("memprof: unknown scenario")

// ParseScenarios reads a list of scenarios, "all" or names separated by
// commas, into ScenarioNames' order. Cold start is always first: it is the
// launch itself.
func ParseScenarios(s string) ([]string, error) {
	if strings.TrimSpace(s) == "all" {
		return slices.Clone(ScenarioNames), nil
	}
	want := map[string]bool{ScenarioColdStart: true}
	for _, n := range strings.Split(s, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if !slices.Contains(ScenarioNames, n) {
			return nil, fmt.Errorf("%w %q: the scenarios are %s", ErrUnknownScenario, n, strings.Join(ScenarioNames, ", "))
		}
		want[n] = true
	}
	var out []string
	for _, n := range ScenarioNames {
		if want[n] {
			out = append(out, n)
		}
	}
	return out, nil
}

// ScenarioRun runs scenarios on a sampled app.
type ScenarioRun struct {
	Sampler  *Sampler
	Driver   ScenarioDriver
	Names    []string
	GCPolicy string
	Params   ScenarioParams
	Build    Build
	// ColdStart is the phase that started the cold start, marked when the
	// process started; the run ends it.
	ColdStart *Phase
	// sleep waits, for the idle scenarios; tests shorten it.
	sleep func(context.Context, time.Duration) error
}

// snapshotAfter are the scenarios that end with a heap snapshot.
var snapshotAfter = map[string]bool{ScenarioColdStart: true, ScenarioLong: true, ScenarioSwitch: true, ScenarioStreaming: true, ScenarioReclaim: true}

// Run runs the scenarios in order, each between a start and an end (or
// fail) phase, writing scenarios.json after each, so that a run cut short
// leaves what it did. A scenario that fails does not stop the others: they
// run on, and comparisons leave the failed one out.
func (r ScenarioRun) Run(ctx context.Context) *ScenarioReport {
	if r.sleep == nil {
		r.sleep = func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}
	}
	rep := &ScenarioReport{Version: ScenarioSetVersion, Params: r.Params, GCPolicy: r.GCPolicy}
	save := func() { _ = writeJSON(filepath.Join(r.Sampler.Dir(), ScenariosFile), rep) }
	for _, n := range r.Names {
		rep.Results = append(rep.Results, ScenarioResult{Name: n, Status: ScenarioSkipped})
	}
	save()
	for i, name := range r.Names {
		if ctx.Err() != nil {
			break
		}
		res := &rep.Results[i]
		var start Phase
		var err error
		if name == ScenarioColdStart && r.ColdStart != nil {
			start = *r.ColdStart
		} else if start, err = r.Sampler.Mark(PhaseStart, name, ""); err != nil {
			res.Status, res.Error = ScenarioFailed, err.Error()
			continue
		}
		res.StartSample, res.StartMS = start.SampleSeq, start.ElapsedMS
		sctx, cancel := context.WithTimeout(ctx, time.Duration(r.Params.TimeoutMS)*time.Millisecond)
		res.Steps, err = r.scenario(sctx, name)
		cancel()
		if err == nil && snapshotAfter[name] {
			var m SnapshotMeta
			if m, err = TakeSnapshot(r.Sampler, name, r.GCPolicy == GCSnapshot, r.Build); err == nil {
				res.Snapshot = m.File
			}
		}
		kind, detail := PhaseEnd, ""
		res.Status = ScenarioPassed
		if err != nil {
			kind, detail = PhaseFail, err.Error()
			res.Status, res.Error = ScenarioFailed, err.Error()
		}
		if end, merr := r.Sampler.Mark(kind, name, detail); merr == nil {
			res.EndSample, res.EndMS = end.SampleSeq, end.ElapsedMS
		} else if err == nil {
			res.Status, res.Error = ScenarioFailed, merr.Error()
		}
		save()
	}
	rep.Complete = ctx.Err() == nil
	save()
	return rep
}

// scenario does one scenario, returning how many operations it did.
func (r ScenarioRun) scenario(ctx context.Context, name string) (int, error) {
	p, d := r.Params, r.Driver
	open := func(ids ...string) (int, error) {
		for i, id := range ids {
			if !d.HasSession(id) {
				return i, fmt.Errorf("the session %s is not in the data: run `aibo-memprof seed` on the data directory first", id)
			}
			if err := d.Open(ctx, id); err != nil {
				return i, fmt.Errorf("opening %s: %w", id, err)
			}
		}
		return len(ids), nil
	}
	switch name {
	case ScenarioColdStart:
		return 0, nil
	case ScenarioIdle:
		return 0, r.sleep(ctx, time.Duration(p.IdleMS)*time.Millisecond)
	case ScenarioReclaim:
		return 0, r.sleep(ctx, time.Duration(p.ReclaimMS)*time.Millisecond)
	case ScenarioLong:
		return open(SeedLongID)
	case ScenarioSequential:
		ids := make([]string, p.OpenSessions)
		for i := range ids {
			ids[i] = SeedOpenID(i)
		}
		return open(ids...)
	case ScenarioSwitch:
		ids := make([]string, p.Switches)
		for i := range ids {
			ids[i] = SeedOpenID(i % 2)
		}
		return open(ids...)
	case ScenarioStreaming:
		if n, err := open(SeedStreamID); err != nil {
			return n, err
		}
		if err := d.Stream(ctx, SeedStreamID); err != nil {
			return 1, fmt.Errorf("streaming: %w", err)
		}
		return 2, nil
	}
	return 0, fmt.Errorf("%w %q", ErrUnknownScenario, name)
}
