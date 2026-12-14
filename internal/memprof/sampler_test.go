package memprof

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOffByDefault(t *testing.T) {
	c, on, err := ConfigFromEnv(func(string) string { return "" })
	if on || err != nil || c != (Config{}) {
		t.Fatalf("no environment: on %v, %v, %+v; want off", on, err, c)
	}
}

func TestConfigFromEnv(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{EnvDir: dir, EnvInterval: "250ms", EnvRun: "r1"}
	c, on, err := ConfigFromEnv(func(k string) string { return env[k] })
	if !on || err != nil || c.Dir != dir || c.Interval != 250*time.Millisecond || c.RunID != "r1" {
		t.Fatalf("got %+v %v %v", c, on, err)
	}
	delete(env, EnvInterval)
	delete(env, EnvRun)
	c, _, _ = ConfigFromEnv(func(k string) string { return env[k] })
	if c.Interval != DefaultInterval || c.RunID == "" {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestBadInterval(t *testing.T) {
	for _, s := range []string{"abc", "5", "1ms", "-5s", "0s", "2h"} {
		if _, err := ParseInterval(s); !errors.Is(err, ErrBadInterval) {
			t.Errorf("%q: %v, want ErrBadInterval", s, err)
		}
		env := map[string]string{EnvDir: t.TempDir(), EnvInterval: s}
		if _, on, err := ConfigFromEnv(func(k string) string { return env[k] }); !on || !errors.Is(err, ErrBadInterval) {
			t.Errorf("env %q: on %v, %v", s, on, err)
		}
	}
	if _, err := Start(Options{Config: Config{Dir: t.TempDir(), Interval: time.Millisecond}}); !errors.Is(err, ErrBadInterval) {
		t.Errorf("Start with 1ms: %v", err)
	}
}

// constProbe gives fixed values, "" for missing.
type constProbe []string

func (p constProbe) Columns() []Column {
	cols := make([]Column, len(p))
	for i := range p {
		cols[i] = Column{Name: "c" + strconv.Itoa(i), Unit: UnitCount}
	}
	return cols
}
func (p constProbe) Read(dst []string) { copy(dst, p) }

func TestSamplesInSequence(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: MinInterval, RunID: "seq"}, Probes: []Probe{GoRuntime{}, constProbe{"7", ""}}})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * MinInterval)
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(); err != nil { // twice is fine
		t.Fatal(err)
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(r.Samples.Rows); n < 4 {
		t.Fatalf("%d samples in 500ms at 100ms", n)
	}
	for _, col := range []string{"run_id", "seq", "time", "elapsed_ms", "dropped", "go_heap_alloc_bytes", "go_heap_inuse_bytes", "go_heap_idle_bytes",
		"go_heap_released_bytes", "go_sys_bytes", "go_stack_inuse_bytes", "go_num_gc", "go_goroutines", "c0", "c1"} {
		if !r.Samples.Has(col) {
			t.Errorf("no column %s", col)
		}
	}
	var last time.Time
	for i := range r.Samples.Rows {
		if seq, _ := r.Samples.Int(i, "seq"); seq != int64(i) {
			t.Errorf("row %d has seq %d", i, seq)
		}
		if r.Samples.Get(i, "run_id") != "seq" {
			t.Errorf("row %d: run %q", i, r.Samples.Get(i, "run_id"))
		}
		at, err := time.Parse(time.RFC3339Nano, r.Samples.Get(i, "time"))
		if err != nil || at.Before(last) {
			t.Errorf("row %d: time %q", i, r.Samples.Get(i, "time"))
		}
		last = at
		if v, ok := r.Samples.Int(i, "go_heap_alloc_bytes"); !ok || v <= 0 {
			t.Errorf("row %d: heap %q", i, r.Samples.Get(i, "go_heap_alloc_bytes"))
		}
		if r.Samples.Get(i, "c0") != "7" || r.Samples.Get(i, "c1") != "" {
			t.Errorf("row %d: c0 %q c1 %q, want 7 and empty", i, r.Samples.Get(i, "c0"), r.Samples.Get(i, "c1"))
		}
	}
	m := r.Meta
	if m.Status != StatusComplete || m.Samples != int64(len(r.Samples.Rows)) || m.Dropped != 0 || m.FormatVersion != FormatVersion ||
		m.RunID != "seq" || m.Sampling.IntervalMS != 100 || m.Sampling.GCBeforeSample || m.Platform.OS == "" || m.Build.Go == "" || m.Ended == nil {
		t.Errorf("meta: %+v", m)
	}
	if r.Unit("go_sys_bytes") != UnitBytes || r.Unit("go_num_gc") != UnitCount {
		t.Errorf("units: %q %q", r.Unit("go_sys_bytes"), r.Unit("go_num_gc"))
	}
}

func TestRunNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if _, err := Start(Options{Config: Config{Dir: dir, Interval: time.Second}}); !errors.Is(err, ErrRunExists) {
		t.Fatalf("second run in the directory: %v", err)
	}
}

func TestPhasesShareTheTimeline(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: time.Hour}, Probes: []Probe{GoRuntime{}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mark("bogus", "x", ""); !errors.Is(err, ErrBadPhase) {
		t.Errorf("bad kind: %v", err)
	}
	if _, err := s.Mark(PhaseMark, " ", ""); !errors.Is(err, ErrBadPhase) {
		t.Errorf("no name: %v", err)
	}
	a, _ := s.Mark(PhaseStart, "open, \"long\"\n<b>", "")
	b, _ := s.Mark(PhaseEnd, "open, \"long\"\n<b>", "ok")
	s.Stop()
	if _, err := s.Mark(PhaseMark, "late", ""); !errors.Is(err, ErrStopped) {
		t.Errorf("after Stop: %v", err)
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Phases) != 2 || r.Phases[0].Name != "open, \"long\"\n<b>" || r.Phases[1].Detail != "ok" || r.Phases[1].Kind != PhaseEnd {
		t.Fatalf("phases: %+v", r.Phases)
	}
	// Each phase took a sample of its own: 0 at Start, then 1 and 2.
	if a.SampleSeq != 1 || b.SampleSeq != 2 || len(r.Samples.Rows) != 4 {
		t.Fatalf("phase samples %d %d, %d rows", a.SampleSeq, b.SampleSeq, len(r.Samples.Rows))
	}
	if ms, _ := r.Samples.Int(int(b.SampleSeq), "elapsed_ms"); ms > b.ElapsedMS {
		t.Errorf("phase at %dms, its sample at %dms", b.ElapsedMS, ms)
	}
}

// failingFile fails every write after the first n.
type failingFile struct {
	n      atomic.Int32
	closed atomic.Bool
}

var errDiskFull = errors.New("disk full")

func (f *failingFile) Write(b []byte) (int, error) {
	if f.n.Add(-1) < 0 {
		return 0, errDiskFull
	}
	return len(b), nil
}
func (f *failingFile) Close() error { f.closed.Store(true); return nil }

func TestWriteFailureIsVisible(t *testing.T) {
	dir := t.TempDir()
	samples := &failingFile{}
	samples.n.Store(2) // the header, and the first sample
	var told []error
	var mu sync.Mutex
	o := Options{Config: Config{Dir: dir, Interval: MinInterval}, Probes: []Probe{GoRuntime{}},
		OnError: func(err error) { mu.Lock(); told = append(told, err); mu.Unlock() }}
	o.create = func(path string) (io.WriteCloser, error) {
		if filepath.Base(path) == SamplesFile {
			return samples, nil
		}
		return createExclusive(path)
	}
	s, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * MinInterval)
	err = s.Stop()
	if !errors.Is(err, errDiskFull) && (err == nil || !strings.Contains(err.Error(), "disk full")) {
		t.Fatalf("Stop: %v, want the write error", err)
	}
	m, _ := ReadMeta(dir)
	if m.Status != StatusPartial || m.WriteFailures == 0 || m.Samples != 1 || !strings.Contains(m.FirstError, "disk full") {
		t.Fatalf("meta: %+v", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 {
		t.Fatalf("told %d times: %v", len(told), told)
	}
	if !samples.closed.Load() {
		t.Error("samples.csv left open")
	}
}

// blockingFile blocks writes until released, as a disk that stalls.
type blockingFile struct {
	release chan struct{}
	header  atomic.Bool
}

func (f *blockingFile) Write(b []byte) (int, error) {
	if f.header.Swap(true) {
		<-f.release
	}
	return len(b), nil
}
func (f *blockingFile) Close() error { return nil }

func TestSlowDiskDropsSamples(t *testing.T) {
	dir := t.TempDir()
	slow := &blockingFile{release: make(chan struct{})}
	var drops atomic.Int32
	o := Options{Config: Config{Dir: dir, Interval: time.Hour}, Buffer: 2, OnError: func(error) { drops.Add(1) }}
	o.create = func(path string) (io.WriteCloser, error) {
		if filepath.Base(path) == SamplesFile {
			return slow, nil
		}
		return createExclusive(path)
	}
	s, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	// The writer is stuck on sample 0; 2 wait; the rest are dropped, and
	// marking a phase does not wait for the disk.
	done := make(chan struct{})
	go func() {
		for i := range 10 {
			s.Mark(PhaseMark, "m"+strconv.Itoa(i), "")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sampling blocked on a slow disk")
	}
	close(slow.release)
	s.Stop()
	m, _ := ReadMeta(dir)
	if m.Dropped < 7 || m.Status != StatusPartial || drops.Load() != 1 {
		t.Fatalf("meta %+v, told %d", m, drops.Load())
	}
	if m.Samples+m.Dropped != 12 { // sample 0, ten phases, the last
		t.Fatalf("%d written + %d dropped, want 12", m.Samples, m.Dropped)
	}
}

func TestStopFlushesEverything(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: time.Hour}, Probes: []Probe{GoRuntime{}}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		s.Mark(PhaseMark, strconv.Itoa(i), "")
	}
	s.Stop()
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Samples.Rows) != 22 || len(r.Phases) != 20 || r.Meta.Samples != 22 || r.Status() != StatusComplete {
		t.Fatalf("%d samples, %d phases, meta %+v", len(r.Samples.Rows), len(r.Phases), r.Meta)
	}
}

func TestRunningRunIsIncomplete(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: time.Hour}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	// As a process that died before Stop leaves it.
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status() != "incomplete" {
		t.Fatalf("status %q", r.Status())
	}
	if _, err := os.Stat(filepath.Join(dir, PhasesFile)); err != nil {
		t.Fatal(err)
	}
}
