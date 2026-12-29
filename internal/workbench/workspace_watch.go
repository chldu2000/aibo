package workbench

import (
	"context"
	"sync"
	"time"
)

// A workspace's changes reach the workbench as hints, which the watcher
// gives watchQuiet after the last change, and at most watchMax after the
// first (cmd/aibo). Files are read again right then. Git's state waits for
// gitQuiet and at most gitMax, counted from the changes themselves: what the
// watcher waited is part of it. A hint does not say which of the two it came
// by, so a stream of changes may have Git's state read before gitMax.
const (
	watchQuiet = 150 * time.Millisecond
	watchMax   = time.Second
	gitQuiet   = 500 * time.Millisecond
	gitMax     = 2 * time.Second
)

type workspaceWatch struct {
	users  int
	cancel context.CancelFunc
	// git is the wait before Git's state is read again, nil when none; first
	// is when the first hint it waits for came.
	git   *time.Timer
	first time.Time
}

// gitDelay is how long Git's state still waits after a hint at now, the
// first one it has not been read for having come at first.
func gitDelay(first, now time.Time) time.Duration {
	return max(0, min(gitQuiet-watchQuiet, first.Add(gitMax-watchMax).Sub(now)))
}

// stopGit ends the wait for Git's state. w.mu is held.
func (watch *workspaceWatch) stopGit() {
	if watch.git != nil {
		watch.git.Stop()
		watch.git = nil
	}
}

func (watch *workspaceWatch) stop() {
	watch.cancel()
	watch.stopGit()
}

// RefreshWorkspace has everything shown of a workspace read again without
// waiting, keeping what is there meanwhile. A read has answered it once its
// snapshot's Refreshed reaches the number returned.
func (w *Workbench) RefreshWorkspace(id string) uint64 {
	w.mu.Lock()
	w.browse.refreshes++
	asked := w.browse.refreshes
	w.browse.markStale(id, func(workspaceReadKey, *workspaceRead) bool { return true })
	if watch := w.watches[id]; watch != nil {
		watch.stopGit()
	}
	w.mu.Unlock()
	w.notify(Change{})
	return asked
}

// workspaceChanged takes the watcher's hint. A watch that ended changes
// nothing.
func (w *Workbench) workspaceChanged(id string, watch *workspaceWatch) {
	w.mu.Lock()
	active := w.watches[id] == watch && !w.closing
	if active {
		w.browse.markStale(id, func(key workspaceReadKey, _ *workspaceRead) bool { return !key.ofGit() })
		w.scheduleGit(id, watch)
	}
	w.mu.Unlock()
	if active {
		w.notify(Change{})
	}
}

// scheduleGit has Git's state read again after its wait. w.mu is held.
func (w *Workbench) scheduleGit(id string, watch *workspaceWatch) {
	now := time.Now()
	if watch.git == nil {
		watch.first = now
	}
	watch.stopGit()
	var timer *time.Timer
	timer = time.AfterFunc(gitDelay(watch.first, now), func() {
		w.mu.Lock()
		// Another hint, a refresh or the end of the watch may have come first.
		due := watch.git == timer && !w.closing
		if due {
			watch.git = nil
			w.browse.markStale(id, func(key workspaceReadKey, _ *workspaceRead) bool { return key.ofGit() })
			w.pumps.Add(1)
		}
		w.mu.Unlock()
		if due {
			defer w.pumps.Done()
			w.notify(Change{})
		}
	})
	watch.git = timer
}

// startWatch watches path for the workspace. w.mu is held.
func (w *Workbench) startWatch(id, path string, watch *workspaceWatch) {
	ctx, cancel := context.WithCancel(context.Background())
	watch.cancel = cancel
	if w.watchWorkspace == nil {
		return
	}
	w.pumps.Add(1)
	go func() {
		defer w.pumps.Done()
		changed := func() {
			if ctx.Err() == nil {
				w.workspaceChanged(id, watch)
			}
		}
		if err := w.watchWorkspace(ctx, path, changed); err != nil && ctx.Err() == nil {
			w.log.Warn("workspace watch stopped", "error", err)
		}
	}()
}

// ObserveWorkspace shares one watcher among the windows showing this workspace.
// The last window releases both cached data and in-flight reads.
func (w *Workbench) ObserveWorkspace(id string) func() {
	ws, ok := w.Workspace(id)
	if !ok {
		return func() {}
	}
	w.mu.Lock()
	if w.closing {
		w.mu.Unlock()
		return func() {}
	}
	if w.watches == nil {
		w.watches = make(map[string]*workspaceWatch)
	}
	watch := w.watches[id]
	if watch == nil {
		watch = &workspaceWatch{}
		w.watches[id] = watch
		w.browse.clear(id)
		w.startWatch(id, ws.Path, watch)
	} else {
		// A newly visible window revalidates finished snapshots, while
		// joining reads already running for another visible window.
		w.browse.markStale(id, func(_ workspaceReadKey, r *workspaceRead) bool { return r.cancel == nil })
	}
	watch.users++
	w.mu.Unlock()
	return sync.OnceFunc(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		watch.users--
		if watch.users == 0 {
			watch.stop()
			delete(w.watches, id)
			w.browse.clear(id)
		}
	})
}
