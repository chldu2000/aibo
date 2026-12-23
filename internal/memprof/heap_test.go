package memprof

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// retained keeps what retainForTest allocated alive between snapshots.
var retained [][]byte

//go:noinline
func retainForTest(n int) {
	for range n {
		b := make([]byte, 64<<10)
		b[0] = 1
		retained = append(retained, b)
	}
}

func TestSnapshotsAndDiff(t *testing.T) {
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 4096 // samples enough of a small test
	defer func() { runtime.MemProfileRate = old }()

	dir := t.TempDir()
	s := launch(t, map[string]string{EnvDir: dir, EnvAddr: "127.0.0.1:0", EnvRun: "heap"})
	base := "http://" + s.Server.Addr()
	snaps := filepath.Join(dir, "fetched")
	a, err := FetchSnapshot(t.Context(), http.DefaultClient, base, snaps, "before", true)
	if err != nil {
		t.Fatal(err)
	}
	retainForTest(256) // 16 MiB
	b, err := FetchSnapshot(t.Context(), http.DefaultClient, base, snaps, "after", true)
	if err != nil {
		t.Fatal(err)
	}
	if a.File != "001-before.pb.gz" || b.File != "002-after.pb.gz" || a.RunID != "heap" || a.PID != os.Getpid() || !a.GC || a.Platform.OS != runtime.GOOS || a.Build.Go == "" {
		t.Fatalf("snapshots %+v %+v", a, b)
	}
	// The same name again is a new file.
	if c, err := FetchSnapshot(t.Context(), http.DefaultClient, base, snaps, "before", false); err != nil || c.File != "003-before.pb.gz" || c.GC {
		t.Fatalf("again: %+v %v", c, err)
	}

	d, err := DiffFiles(filepath.Join(snaps, a.File), filepath.Join(snaps, b.File), 10, false)
	if err != nil {
		t.Fatal(err)
	}
	inuse := d.Metrics[0]
	if inuse.Metric != InuseSpace || inuse.Delta < 8<<20 {
		t.Fatalf("in use grew %d", inuse.Delta)
	}
	hot := inuse.Top[0]
	if !strings.HasSuffix(hot.Func, "retainForTest") || hot.Delta < 8<<20 || hot.Delta != hot.New-hot.Base {
		t.Fatalf("top in-use change %+v", hot)
	}
	if d.Metrics[1].Metric != AllocSpace || d.Metrics[1].Delta < 8<<20 {
		t.Fatalf("alloc %+v", d.Metrics[1])
	}
	for _, w := range d.Warnings {
		if strings.Contains(w, "different processes") {
			t.Errorf("one process, warned %q", w)
		}
	}
	// Backwards, the changes are negative, and it says so.
	r, err := DiffFiles(filepath.Join(snaps, b.File), filepath.Join(snaps, a.File), 10, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Metrics[0].Delta != -inuse.Delta || !strings.Contains(strings.Join(r.Warnings, " "), "older than the base") {
		t.Fatalf("reversed: %d, %q", r.Metrics[0].Delta, r.Warnings)
	}
	var out bytes.Buffer
	d.WriteText(&out)
	if !strings.Contains(out.String(), "retainForTest") || !strings.Contains(out.String(), "delta = new - base") {
		t.Fatalf("text:\n%s", out.String())
	}
	retained = nil
}

func TestDiffAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	info := CurrentInfo("r", CurrentBuild())
	a, err := WriteSnapshot(dir, "a", false, info)
	if err != nil {
		t.Fatal(err)
	}
	info.PID++
	b, err := WriteSnapshot(dir, "b", false, info)
	if err != nil {
		t.Fatal(err)
	}
	d, err := DiffFiles(filepath.Join(dir, a.File), filepath.Join(dir, b.File), 5, false)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(d.Warnings, "\n")
	for _, want := range []string{"different processes", "No GC ran", "sample about one allocation every"} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning %q in\n%s", want, all)
		}
	}
	// Without the .json, it cannot tell.
	os.Remove(filepath.Join(dir, strings.TrimSuffix(b.File, ".pb.gz")+".json"))
	d, _ = DiffFiles(filepath.Join(dir, a.File), filepath.Join(dir, b.File), 5, false)
	if !strings.Contains(strings.Join(d.Warnings, " "), "no .json") {
		t.Errorf("warnings %q", d.Warnings)
	}
}

func TestSnapshotUnavailable(t *testing.T) {
	dir := t.TempDir()
	// Nothing listens there.
	ln := httptest.NewServer(http.NotFoundHandler())
	url := ln.URL
	ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := FetchSnapshot(ctx, http.DefaultClient, url, dir, "x", false); err == nil {
		t.Fatal("no error from a closed port")
	}
	// Something else listens there.
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if _, err := FetchSnapshot(ctx, http.DefaultClient, other.URL, dir, "x", false); err == nil || !strings.Contains(err.Error(), "profiling build") {
		t.Fatalf("not an aibo: %v", err)
	}
	// It says it is one, but sends no profile.
	garbled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/memprof/info" {
			json.NewEncoder(w).Encode(Info{RunID: "x"})
			return
		}
		w.Write([]byte{0x1f, 0x8b, 1, 2, 3})
	}))
	defer garbled.Close()
	if _, err := FetchSnapshot(ctx, http.DefaultClient, garbled.URL, dir, "x", false); err == nil || !strings.Contains(err.Error(), "no heap profile") {
		t.Fatalf("garbled: %v", err)
	}
	if _, err := FetchSnapshot(ctx, http.DefaultClient, garbled.URL, dir, "///", false); err != ErrBadSnapshotName {
		t.Fatalf("bad name: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files left: %v", entries)
	}
}

func TestDamagedSnapshot(t *testing.T) {
	dir := t.TempDir()
	m, err := WriteSnapshot(dir, "ok", false, CurrentInfo("", CurrentBuild()))
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, m.File)
	data, _ := os.ReadFile(good)
	for name, bad := range map[string][]byte{
		"cut":   data[:len(data)/2],
		"empty": nil,
		"text":  []byte("not a profile at all"),
	} {
		p := filepath.Join(dir, name+".pb.gz")
		os.WriteFile(p, bad, 0o644)
		if _, err := DiffFiles(good, p, 5, false); err == nil || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
