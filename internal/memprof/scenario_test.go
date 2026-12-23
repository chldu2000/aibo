package memprof

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDriver opens and streams at once, or blocks until its context ends.
type fakeDriver struct {
	mu       sync.Mutex
	ops      []string
	block    string // the session whose Open blocks
	missing  bool
	canceled int // operations that ended with their context
}

func (d *fakeDriver) HasSession(string) bool { return !d.missing }

func (d *fakeDriver) Open(ctx context.Context, id string) error {
	d.mu.Lock()
	d.ops = append(d.ops, "open "+id)
	d.mu.Unlock()
	if id == d.block {
		<-ctx.Done()
		d.mu.Lock()
		d.canceled++
		d.mu.Unlock()
		return ctx.Err()
	}
	return nil
}

func (d *fakeDriver) Stream(_ context.Context, id string) error {
	d.mu.Lock()
	d.ops = append(d.ops, "stream "+id)
	d.mu.Unlock()
	return nil
}

var testParams = ScenarioParams{LongMessages: 3, MessageBytes: 10, OpenSessions: 3, OpenSessionMessages: 2, Switches: 4,
	StreamChunks: 2, StreamChunkBytes: 4, IdleMS: 1, ReclaimMS: 1, TimeoutMS: 2000}

func runScenarios(t *testing.T, d ScenarioDriver, params ScenarioParams) (*ScenarioReport, *Run) {
	t.Helper()
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: time.Hour}, Probes: []Probe{GoRuntime{}}})
	if err != nil {
		t.Fatal(err)
	}
	cold, _ := s.Mark(PhaseStart, ScenarioColdStart, "")
	rep := ScenarioRun{Sampler: s, Driver: d, Names: ScenarioNames, GCPolicy: GCSnapshot, Params: params, Build: CurrentBuild(), ColdStart: &cold,
		sleep: func(context.Context, time.Duration) error { return nil }}.Run(context.Background())
	s.Stop()
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	return rep, r
}

func phaseList(r *Run) []string {
	var out []string
	for _, p := range r.Phases {
		out = append(out, p.Kind+" "+p.Name)
	}
	return out
}

// Two runs do the same, in the same order, on the same inputs.
func TestScenariosRepeat(t *testing.T) {
	d1, d2 := &fakeDriver{}, &fakeDriver{}
	rep1, run1 := runScenarios(t, d1, testParams)
	rep2, run2 := runScenarios(t, d2, testParams)
	if !reflect.DeepEqual(phaseList(run1), phaseList(run2)) || !reflect.DeepEqual(d1.ops, d2.ops) {
		t.Fatalf("runs differ:\n%q\n%q\n%q\n%q", phaseList(run1), phaseList(run2), d1.ops, d2.ops)
	}
	if !reflect.DeepEqual(rep1.Params, rep2.Params) || run1.Scenarios == nil || run1.Scenarios.Params != testParams || !run1.Scenarios.Complete {
		t.Fatalf("scenarios.json: %+v", run1.Scenarios)
	}
	// 1 + 3 + 4 opens, then the stream.
	if len(d1.ops) != 1+3+4+2 || d1.ops[len(d1.ops)-1] != "stream "+SeedStreamID || d1.ops[4] != "open "+SeedOpenID(0) || d1.ops[5] != "open "+SeedOpenID(1) {
		t.Fatalf("ops %q", d1.ops)
	}
	snaps := 0
	for _, res := range rep1.Results {
		if res.Status != ScenarioPassed || res.EndSample <= res.StartSample || res.EndMS < res.StartMS {
			t.Errorf("%+v", res)
		}
		if res.Snapshot != "" {
			snaps++
		}
	}
	if snaps != 5 || len(run1.Snapshots) != 5 || !run1.Snapshots[0].GC {
		t.Fatalf("%d snapshots, %+v", snaps, run1.Snapshots)
	}
	// Each scenario starts, (snapshots,) and ends, in order.
	want := []string{"start cold-start", "snapshot cold-start", "end cold-start", "start idle", "end idle", "start long-session", "snapshot long-session", "end long-session"}
	if got := phaseList(run1)[:len(want)]; !reflect.DeepEqual(got, want) {
		t.Fatalf("phases %q", got)
	}
}

func TestScenarioTimesOut(t *testing.T) {
	p := testParams
	p.TimeoutMS = 100
	d := &fakeDriver{block: SeedLongID}
	rep, run := runScenarios(t, d, p)
	long, _ := rep.Result(ScenarioLong)
	if long.Status != ScenarioFailed || !strings.Contains(long.Error, "deadline") {
		t.Fatalf("long session: %+v", long)
	}
	if d.canceled != 1 {
		t.Fatal("the blocked operation was not canceled")
	}
	// The others ran on.
	if s, _ := rep.Result(ScenarioStreaming); s.Status != ScenarioPassed {
		t.Fatalf("streaming: %+v", s)
	}
	if !strings.Contains(strings.Join(phaseList(run), ","), "fail long-session") {
		t.Fatalf("phases %q", phaseList(run))
	}
}

func TestScenarioWithoutData(t *testing.T) {
	rep, _ := runScenarios(t, &fakeDriver{missing: true}, testParams)
	long, _ := rep.Result(ScenarioLong)
	if long.Status != ScenarioFailed || !strings.Contains(long.Error, "seed") {
		t.Fatalf("%+v", long)
	}
}

func TestParseScenarios(t *testing.T) {
	if n, err := ParseScenarios("all"); err != nil || !reflect.DeepEqual(n, ScenarioNames) {
		t.Fatal(n, err)
	}
	n, err := ParseScenarios("switch, long-session")
	if err != nil || !reflect.DeepEqual(n, []string{ScenarioColdStart, ScenarioLong, ScenarioSwitch}) {
		t.Fatal(n, err)
	}
	if _, err := ParseScenarios("long-session,nope"); !errors.Is(err, ErrUnknownScenario) {
		t.Fatal(err)
	}
}

func TestSeedText(t *testing.T) {
	a, b := SeedText("s", 1, 100), SeedText("s", 2, 100)
	if len(a) != 100 || a == b || a != SeedText("s", 1, 100) || len(SeedText("long-session-name", 1, 4)) != 4 {
		t.Fatalf("%q %q", a, b)
	}
	if got := SeedSessions(testParams); len(got) != 1+3+1 || got[0].Messages != 3 || got[1].ID != SeedOpenID(0) {
		t.Fatalf("%+v", got)
	}
}
