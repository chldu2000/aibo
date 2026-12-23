package memprof

import (
	"os"
	"runtime"
	"testing"
)

func TestProcessProbe(t *testing.T) {
	dst := make([]string, len(Process{}.Columns()))
	Process{PID: os.Getpid()}.Read(dst)
	if dst[0] == "" {
		t.Fatal("no pid")
	}
	if runtime.GOOS != "windows" {
		// Elsewhere the values are unavailable, and say why; the Go
		// metrics go on.
		if dst[1] != "" || dst[2] != "" || dst[3] != ErrUnsupported.Error() {
			t.Fatalf("got %q", dst)
		}
		return
	}
	if dst[1] == "" || dst[2] == "" || dst[3] != "" {
		t.Fatalf("got %q", dst)
	}
}

// A process that cannot be read leaves its values empty, says why, and
// the other probes' values are still sampled.
func TestProcessUnavailable(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: MinInterval}, Probes: []Probe{GoRuntime{}, Process{PID: 0x7ffffff0}}})
	if err != nil {
		t.Fatal(err)
	}
	s.Stop()
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range r.Samples.Rows {
		if r.Samples.Get(i, "proc_private_bytes") != "" || r.Samples.Get(i, "proc_error") == "" {
			t.Fatalf("row %d: private %q error %q", i, r.Samples.Get(i, "proc_private_bytes"), r.Samples.Get(i, "proc_error"))
		}
		if _, ok := r.Samples.Int(i, "go_heap_alloc_bytes"); !ok {
			t.Fatalf("row %d: no Go heap", i)
		}
	}
	if r.Meta.Status != StatusComplete {
		t.Fatalf("an unreadable process fails the run: %+v", r.Meta)
	}
}
