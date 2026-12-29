package workbench

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
)

// Snapshot is an immutable, nonblocking workspace read, shared by windows.
type Snapshot[T any] struct {
	// Value is what the last successful read found, when Ready. An empty
	// directory, a clean repository and an empty file are such results.
	Value T
	Ready bool
	// Err is why the last read failed, until one succeeds. With Ready, Value
	// is from before the failure and may be out of date.
	Err error
	// Pending is set while a read runs, also one refreshing Value.
	Pending bool
	// Refreshed is the last RefreshWorkspace that a finished read answers:
	// a read already running when it was asked does not.
	Refreshed uint64
}

// The previews and the diffs no window shows are kept, to show at once when
// opened again, up to this many and this much text; the least recently used
// go first. A preview is at most maxPreviewBytes, so the text allows 16 of
// the largest. TestContentHistoryMemory measures what they hold.
const (
	maxContentHistory      = 32
	maxContentHistoryBytes = 8 << 20
)

type workspaceReadKey struct{ workspace, kind, path string }

// content tells the reads limited in number, those of one file's text.
func (k workspaceReadKey) content() bool { return k.kind == "file" || k.kind == "diff" }

// ofGit tells the reads that follow the slower schedule of Git's state.
func (k workspaceReadKey) ofGit() bool { return k.kind == "git" || k.kind == "diff" }

// workspaceRead is what is known of one key, and the read running for it.
type workspaceRead struct {
	cancel context.CancelFunc // of the read running, nil when none does
	value  any                // valid when ready
	ready  bool
	err    error
	// stale is set when the workspace changed since the last read began: the
	// next request starts another, once that one finished.
	stale bool
	// serving is the last refresh asked when the read running began, served
	// the same of the last read finished.
	serving, served uint64
	used            uint64 // when last requested, by workspaceReads.clock
	size            int
}

// workspaceReads are the reads of the workspaces windows show, under w.mu.
type workspaceReads struct {
	byKey map[workspaceReadKey]*workspaceRead
	// last is closed when the last read begun for a key ends. A read
	// canceled may take a moment to: the next one of its key waits for it.
	last map[workspaceReadKey]chan struct{}
	// shown is the file or the diff each window shows (ShowContent).
	shown     map[string]workspaceReadKey
	clock     uint64
	refreshes uint64
}

func readWorkspace[T any](w *Workbench, key workspaceReadKey, load func(context.Context) (T, error)) Snapshot[T] {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := &w.browse
	r := b.byKey[key]
	if r == nil {
		if w.closing {
			return Snapshot[T]{Err: context.Canceled, Refreshed: b.refreshes}
		}
		if b.byKey == nil {
			b.byKey = make(map[workspaceReadKey]*workspaceRead)
		}
		r = &workspaceRead{stale: true}
		b.byKey[key] = r
	}
	b.clock++
	r.used = b.clock
	if r.stale && r.cancel == nil && !w.closing {
		startRead(w, key, r, load)
		b.trim()
	}
	snap := Snapshot[T]{Ready: r.ready, Err: r.err, Pending: r.cancel != nil, Refreshed: r.served}
	if r.ready {
		snap.Value = r.value.(T)
	}
	return snap
}

// startRead reads key in the background. w.mu is held.
func startRead[T any](w *Workbench, key workspaceReadKey, r *workspaceRead, load func(context.Context) (T, error)) {
	b := &w.browse
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.stale, r.serving = cancel, false, b.refreshes
	if b.last == nil {
		b.last = make(map[workspaceReadKey]chan struct{})
	}
	before, ended := b.last[key], make(chan struct{})
	b.last[key] = ended
	w.pumps.Add(1)
	go func() {
		defer w.pumps.Done()
		defer cancel()
		if before != nil {
			<-before
		}
		var value T
		err := ctx.Err()
		if err == nil {
			value, err = load(ctx)
		}
		w.mu.Lock()
		// Released or evicted meanwhile, the read is no longer its key's.
		current := !w.closing && b.byKey[key] == r
		if current {
			r.finish(value, err)
			b.trim()
		}
		if b.last[key] == ended {
			delete(b.last, key)
		}
		close(ended)
		w.mu.Unlock()
		if current {
			w.notify(Change{})
		}
	}()
}

// finish takes a read's result. A failure that may pass keeps the last
// success beside it.
func (r *workspaceRead) finish(value any, err error) {
	r.cancel, r.served = nil, r.serving
	switch {
	case err == nil:
		r.value, r.ready, r.err, r.size = value, true, nil, contentSize(value)
	case supersedes(err):
		r.value, r.ready, r.err, r.size = nil, false, err, 0
	default:
		r.err = err
	}
}

// supersedes reports whether a failure says what is there now, as that the
// file is gone, rather than that reading it did not work out: what was read
// before is then wrong, not merely old.
func supersedes(err error) bool {
	for _, known := range []error{
		fs.ErrNotExist, syscall.ENOTDIR, ErrPreviewBinary, ErrPreviewSpecial, ErrNotReadable,
		ErrNotRepository, ErrGitLarge, ErrNoSuchWorkspace,
	} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}

func contentSize(value any) int {
	switch v := value.(type) {
	case TextPreview:
		return len(v.Text)
	case ChangeDiff:
		return len(v.Patch) + len(v.AddedText)
	}
	return 0
}

// trim forgets the least recently used previews and diffs over the limits,
// but none a window shows.
func (b *workspaceReads) trim() {
	pinned := make(map[workspaceReadKey]bool, len(b.shown))
	for _, key := range b.shown {
		pinned[key] = true
	}
	for {
		n, size := 0, 0
		var oldest workspaceReadKey
		for key, r := range b.byKey {
			if !key.content() || pinned[key] {
				continue
			}
			if n == 0 || r.used < b.byKey[oldest].used {
				oldest = key
			}
			n++
			size += r.size
		}
		if n <= maxContentHistory && size <= maxContentHistoryBytes {
			return
		}
		b.drop(oldest)
	}
}

func (b *workspaceReads) drop(key workspaceReadKey) {
	if r := b.byKey[key]; r.cancel != nil {
		r.cancel()
	}
	delete(b.byKey, key)
}

// clear cancels and forgets a workspace's reads.
func (b *workspaceReads) clear(id string) {
	for key := range b.byKey {
		if key.workspace == id {
			b.drop(key)
		}
	}
}

// markStale has the reads of a workspace that match read again when next
// requested. What they found stays until then.
func (b *workspaceReads) markStale(id string, match func(workspaceReadKey, *workspaceRead) bool) {
	for key, r := range b.byKey {
		if key.workspace == id && match(key, r) {
			r.stale = true
		}
	}
}

// ShowContent tells which file or change of a workspace a window shows, to
// keep its content however many others are opened: a file by its path, or a
// change; neither when it shows none.
func (w *Workbench) ShowContent(viewer, id, file string, change *GitChange) {
	var key workspaceReadKey
	switch {
	case change != nil:
		key = diffKey(id, *change)
	case file != "":
		key = workspaceReadKey{id, "file", file}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	b := &w.browse
	if b.shown[viewer] == key {
		return
	}
	if key == (workspaceReadKey{}) {
		delete(b.shown, viewer)
	} else {
		if b.shown == nil {
			b.shown = make(map[string]workspaceReadKey)
		}
		b.shown[viewer] = key
	}
	b.trim()
}

func (w *Workbench) Directory(id, rel string) Snapshot[DirectoryListing] {
	return readWorkspace(w, workspaceReadKey{id, "directory", rel}, func(ctx context.Context) (DirectoryListing, error) {
		return w.BrowseDirectory(ctx, id, rel)
	})
}

func (w *Workbench) FilePreview(id, rel string) Snapshot[TextPreview] {
	return readWorkspace(w, workspaceReadKey{id, "file", rel}, func(ctx context.Context) (TextPreview, error) {
		return w.PreviewFile(ctx, id, rel)
	})
}
