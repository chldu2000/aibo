package workbench

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// slowRead is a read the test lets go, one at a time. It ignores being
// canceled, as a read stuck in the system would.
type slowRead struct {
	mu                  sync.Mutex
	begun, running, top int
	results             chan slowResult
}

type slowResult struct {
	value string
	err   error
}

func newSlowRead() *slowRead { return &slowRead{results: make(chan slowResult)} }

func (s *slowRead) load(context.Context) (string, error) {
	s.mu.Lock()
	s.begun++
	s.running++
	s.top = max(s.top, s.running)
	s.mu.Unlock()
	r := <-s.results
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
	return r.value, r.err
}

func (s *slowRead) count() (begun, top int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.begun, s.top
}

// watched is a workbench with one workspace, whose watcher the test is.
func watched(t *testing.T) (w *Workbench, id string, hints chan func()) {
	t.Helper()
	hints = make(chan func(), 8)
	w, err := Open(Options{DataDir: t.TempDir(), WatchWorkspace: func(ctx context.Context, _ string, hint func()) error {
		hints <- hint
		<-ctx.Done()
		return ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	ws, err := w.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return w, ws.ID, hints
}

// Changes during a read, the first or a later one, let it finish and show,
// and have one more follow, however many they are and windows ask.
func TestChangesDuringRead(t *testing.T) {
	w, id, hints := watched(t)
	defer w.ObserveWorkspace(id)()
	hint := <-hints
	defer w.ObserveWorkspace(id)()
	slow, key := newSlowRead(), workspaceReadKey{id, "directory", "."}
	// Two windows draw.
	read := func() Snapshot[string] {
		readWorkspace(w, key, slow.load)
		return readWorkspace(w, key, slow.load)
	}
	if r := read(); r.Ready || !r.Pending || r.Err != nil {
		t.Fatalf("the first read: %+v", r)
	}
	last := ""
	for i, value := range []string{"one", "two", ""} {
		eventually(t, func() bool { n, _ := slow.count(); return n == i+1 })
		if i < 2 {
			for range 5 {
				hint()
				if r := read(); r.Ready != (i > 0) || r.Value != last || !r.Pending {
					t.Fatalf("during read %d: %+v", i+1, r)
				}
			}
		}
		slow.results <- slowResult{value: value}
		// The result shows though another read is already due.
		eventually(t, func() bool { r := read(); return r.Ready && r.Value == value })
		last = value
	}
	time.Sleep(20 * time.Millisecond)
	if r := read(); r.Pending || !r.Ready || r.Value != "" {
		t.Errorf("an empty result: %+v", r)
	}
	if begun, top := slow.count(); begun != 3 || top != 1 {
		t.Errorf("%d reads, %d at once; want 3, one at a time", begun, top)
	}
	// Nothing reads what no window asks for.
	hint()
	time.Sleep(20 * time.Millisecond)
	if begun, _ := slow.count(); begun != 3 {
		t.Errorf("a read nobody asked for")
	}
}

// A failure that may pass keeps the last result and says so, until a
// change or a refresh reads again; one that says the target is gone does
// not.
func TestReadFailures(t *testing.T) {
	w, id, hints := watched(t)
	defer w.ObserveWorkspace(id)()
	hint := <-hints
	slow, key := newSlowRead(), workspaceReadKey{id, "directory", "."}
	read := func() Snapshot[string] { return readWorkspace(w, key, slow.load) }
	finish := func(value string, err error) Snapshot[string] {
		t.Helper()
		read()
		slow.results <- slowResult{value, err}
		eventually(t, func() bool { return !read().Pending })
		return read()
	}
	if r := finish("", ErrGitTimeout); r.Ready || !errors.Is(r.Err, ErrGitTimeout) {
		t.Errorf("a first failure: %+v", r)
	}
	hint()
	if r := read(); !r.Pending || r.Err == nil {
		t.Errorf("the error does not stay while it is tried again: %+v", r)
	}
	if r := finish("list", nil); !r.Ready || r.Err != nil || r.Value != "list" {
		t.Errorf("a success: %+v", r)
	}
	hint()
	if r := finish("", ErrGitTimeout); !r.Ready || r.Value != "list" || !errors.Is(r.Err, ErrGitTimeout) {
		t.Errorf("a failure after a success: %+v", r)
	}
	if begun, _ := slow.count(); begun != 3 {
		t.Errorf("%d reads: a failure was tried again unasked", begun)
	}
	w.RefreshWorkspace(id)
	if r := finish("newer", nil); r.Value != "newer" || r.Err != nil {
		t.Errorf("tried again: %+v", r)
	}
	hint()
	if r := finish("", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}); r.Ready || r.Value != "" || !errors.Is(r.Err, fs.ErrNotExist) {
		t.Errorf("the target gone: %+v", r)
	}
}

// A refresh starts at once and is answered by a read begun after it: one
// more, however often it is asked while another runs.
func TestRefreshDuringRead(t *testing.T) {
	w, id, hints := watched(t)
	defer w.ObserveWorkspace(id)()
	hint := <-hints
	slow, key := newSlowRead(), workspaceReadKey{id, "git", ""}
	read := func() Snapshot[string] { return readWorkspace(w, key, slow.load) }
	read()
	eventually(t, func() bool { n, _ := slow.count(); return n == 1 })
	hint() // its wait is over with the refresh
	var asked uint64
	for range 5 {
		asked = w.RefreshWorkspace(id)
		read()
	}
	slow.results <- slowResult{value: "before"}
	eventually(t, func() bool { return read().Ready })
	if r := read(); r.Refreshed >= asked || !r.Pending {
		t.Errorf("a read begun before the refresh answers it: %+v, asked %d", r, asked)
	}
	slow.results <- slowResult{err: ErrGitTimeout}
	eventually(t, func() bool { return !read().Pending })
	if r := read(); r.Refreshed < asked || r.Value != "before" {
		t.Errorf("a failure does not answer the refresh: %+v, asked %d", r, asked)
	}
	time.Sleep(gitQuiet)
	read()
	if begun, top := slow.count(); begun != 2 || top != 1 {
		t.Errorf("%d reads, %d at once; want 2, one at a time", begun, top)
	}
}

// What a read finds after the last window closed is dropped, and the next
// window's read waits for it to end.
func TestLateRead(t *testing.T) {
	w, id, hints := watched(t)
	slow, key := newSlowRead(), workspaceReadKey{id, "directory", "."}
	read := func() Snapshot[string] { return readWorkspace(w, key, slow.load) }
	release := w.ObserveWorkspace(id)
	<-hints
	read()
	eventually(t, func() bool { n, _ := slow.count(); return n == 1 })
	release()
	defer w.ObserveWorkspace(id)()
	<-hints
	read()
	time.Sleep(20 * time.Millisecond)
	if begun, _ := slow.count(); begun != 1 {
		t.Error("two reads of the same at once")
	}
	slow.results <- slowResult{value: "late"}
	eventually(t, func() bool { n, _ := slow.count(); return n == 2 })
	if r := read(); r.Ready {
		t.Errorf("a late result shows: %+v", r)
	}
	slow.results <- slowResult{value: "new"}
	eventually(t, func() bool { return read().Value == "new" })
	if _, top := slow.count(); top != 1 {
		t.Errorf("%d reads at once", top)
	}
}

func TestGitDelay(t *testing.T) {
	first := time.Now()
	for _, c := range []struct{ after, want time.Duration }{
		{0, 350 * time.Millisecond},
		{600 * time.Millisecond, 350 * time.Millisecond},
		{800 * time.Millisecond, 200 * time.Millisecond},
		{time.Second, 0},
		{3 * time.Second, 0},
	} {
		if got := gitDelay(first, first.Add(c.after)); got != c.want {
			t.Errorf("%v after the first hint: %v, want %v", c.after, got, c.want)
		}
	}
}

// Under changes without end, files are read at every hint and Git's state
// on its own schedule, neither put off for good; then once more.
func TestRefreshSchedules(t *testing.T) {
	w, id, hints := watched(t)
	defer w.ObserveWorkspace(id)()
	hint := <-hints
	counter := func(kind string) (read func() int) {
		var mu sync.Mutex
		n := 0
		return func() int {
			readWorkspace(w, workspaceReadKey{id, kind, ""}, func(context.Context) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				n++
				return n, nil
			})
			mu.Lock()
			defer mu.Unlock()
			return n
		}
	}
	files, git := counter("directory"), counter("git")
	eventually(t, func() bool { return files() == 1 && git() == 1 })
	hint()
	eventually(t, func() bool { return files() == 2 })
	if git() != 1 {
		t.Error("Git's state did not wait")
	}
	start := time.Now()
	for time.Since(start) < 2500*time.Millisecond {
		hint()
		for range 10 {
			files()
			git()
			time.Sleep(10 * time.Millisecond)
		}
	}
	f, g := files(), git()
	if f < 10 {
		t.Errorf("files read %d times", f)
	}
	// About once a second.
	if g < 3 || g > 5 {
		t.Errorf("Git's state read %d times", g)
	}
	eventually(t, func() bool { return git() == g+1 })
	time.Sleep(gitQuiet)
	if n := git(); n != g+1 {
		t.Errorf("Git's state read %d times more after the last change", n-g)
	}
}

// Many previews opened: those the two windows show stay, the others go by
// when they were last used, and all with the last window.
func TestContentHistory(t *testing.T) {
	w, id, _ := watched(t)
	first, second := w.ObserveWorkspace(id), w.ObserveWorkspace(id)
	change := GitChange{Group: GitUnstaged, Code: "M", Path: "shown"}
	open := func(key workspaceReadKey, size int) {
		t.Helper()
		eventually(t, func() bool {
			if key.kind == "diff" {
				return readWorkspace(w, key, func(context.Context) (ChangeDiff, error) {
					return ChangeDiff{Patch: strings.Repeat("d", size)}, nil
				}).Ready
			}
			return readWorkspace(w, key, func(context.Context) (TextPreview, error) {
				return TextPreview{Text: strings.Repeat("f", size)}, nil
			}).Ready
		})
	}
	file := func(i int) workspaceReadKey { return workspaceReadKey{id, "file", fmt.Sprint(i)} }
	kept := func(key workspaceReadKey) bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.browse.byKey[key] != nil
	}
	w.ShowContent("one", id, "shown", nil)
	w.ShowContent("two", id, "", &change)
	shown := []workspaceReadKey{{id, "file", "shown"}, diffKey(id, change)}
	for _, key := range shown {
		open(key, maxPreviewBytes)
	}
	for i := range maxContentHistory {
		open(file(i), 1)
	}
	open(file(0), 1) // used again
	open(file(maxContentHistory), 1)
	if !kept(file(0)) || kept(file(1)) || !kept(file(2)) {
		t.Error("not the least recently used went")
	}
	for i := range 40 {
		open(file(100+i), maxPreviewBytes)
	}
	size := 0
	w.mu.Lock()
	for key, r := range w.browse.byKey {
		if key != shown[0] && key != shown[1] {
			size += r.size
		}
	}
	w.mu.Unlock()
	if size > maxContentHistoryBytes || !kept(file(139)) {
		t.Errorf("%d bytes kept, the last file %v", size, kept(file(139)))
	}
	for _, key := range shown {
		if !kept(key) {
			t.Errorf("%s of a window is gone", key.kind)
		}
	}
	first()
	if !kept(shown[0]) {
		t.Error("released while another window shows the workspace")
	}
	second()
	w.mu.Lock()
	defer w.mu.Unlock()
	if n := len(w.browse.byKey); n != 0 {
		t.Errorf("%d reads kept without a window", n)
	}
}

// The heap that many of the largest previews leave behind stays near the
// limit chosen for them.
func TestContentHistoryMemory(t *testing.T) {
	w, id, _ := watched(t)
	release := w.ObserveWorkspace(id)
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	before := heap()
	for i := range 64 {
		key := workspaceReadKey{id, "file", fmt.Sprint(i)}
		eventually(t, func() bool {
			return readWorkspace(w, key, func(context.Context) (TextPreview, error) {
				return TextPreview{Text: strings.Repeat("x", maxPreviewBytes)}, nil
			}).Ready
		})
	}
	held := heap() - before
	release()
	after := heap() - before
	t.Logf("64 previews of %d KiB: %d KiB held, %d KiB once released", maxPreviewBytes>>10, held>>10, after>>10)
	if held > maxContentHistoryBytes+2<<20 {
		t.Errorf("%d KiB held", held>>10)
	}
	if after > 2<<20 {
		t.Errorf("%d KiB held once released", after>>10)
	}
}

// A workspace moved is read, and watched, where it is now; one removed
// keeps nothing read.
func TestReadsOfMovedWorkspace(t *testing.T) {
	w, id, hints := watched(t)
	defer w.ObserveWorkspace(id)()
	old := <-hints
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "moved.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return w.Directory(id, ".").Ready })
	if err := w.Relocate(id, dir); err != nil {
		t.Fatal(err)
	}
	if r := w.Directory(id, "."); r.Ready {
		t.Errorf("shows what was at the old folder: %+v", r)
	}
	eventually(t, func() bool { return len(w.Directory(id, ".").Value.Entries) == 1 })
	hint := <-hints
	eventually(t, func() bool { return !w.Directory(id, ".").Pending })
	old()
	if w.Directory(id, ".").Pending {
		t.Error("the old folder's watcher still counts")
	}
	if err := os.Remove(filepath.Join(dir, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	hint()
	eventually(t, func() bool { r := w.Directory(id, "."); return r.Ready && len(r.Value.Entries) == 0 })
	if err := w.RemoveWorkspace(id); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if n := len(w.browse.byKey); n != 0 {
		t.Errorf("%d reads kept of a removed workspace", n)
	}
}
