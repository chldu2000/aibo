package workbench

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Restoring files is the Agent's doing. What aibo adds is telling the user,
// before, what would be written over, and making sure right before it is done
// that this is still so.

// FilePreview is what the Agent would restore.
type FilePreview struct {
	Files                 []RestoredFile
	Insertions, Deletions int
	// Skipped counts files the Agent says it cannot restore.
	Skipped int

	stamp string // the files as they were
}

// RestoredFile is a file to be put back.
type RestoredFile struct {
	// Path is relative to the workspace, with slashes, when it is in it.
	Path string
	// Later is set when something other than the turns that leave seems to
	// have changed it last: that change would be lost too.
	Later bool
}

// laterSlack allows for the clocks of the file system and of the events.
const laterSlack = time.Second

// hashedSize is up to which size files are compared by their content.
const hashedSize = 64 << 20

// previewFiles asks the Agent what going back to p's checkpoint changes. The
// preview is nil when there is no checkpoint. wanted is connect's.
func (w *Workbench) previewFiles(id string, p rollbackPlan, wanted func() error) (*FilePreview, agent.FileRewinder, error) {
	if p.checkpoint == "" {
		return nil, nil, nil
	}
	native, err := w.connect(id, wanted)
	if err != nil {
		return nil, nil, err
	}
	rw, ok := native.(agent.FileRewinder)
	if !ok {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	r, err := rw.PreviewFiles(ctx, p.checkpoint)
	if errors.Is(err, agent.ErrNoCheckpoint) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	f := &FilePreview{Insertions: r.Insertions, Deletions: r.Deletions, Skipped: r.Skipped}
	stamp := []any{p.checkpoint, r.Insertions, r.Deletions, r.Skipped}
	slices.Sort(r.Files)
	for _, path := range r.Files {
		abs := absIn(p.workspace, path)
		state, modified := fileState(abs)
		stamp = append(stamp, path, state)
		at, known := p.changed[fileKey(abs)]
		f.Files = append(f.Files, RestoredFile{Path: shownIn(p.workspace, abs), Later: !known || modified.After(at.Add(laterSlack))})
	}
	f.stamp = stampOf(stamp...)
	return f, rw, nil
}

// restoreFiles restores p's files, if they still are as seen, and tells in r
// what became of them. An error says nothing was done.
func (w *Workbench) restoreFiles(id string, s *session, p rollbackPlan, seen *FilePreview, r *RollbackResult) error {
	now, rw, err := w.previewFiles(id, p, nil)
	if err != nil {
		return err
	}
	if now == nil || now.stamp != seen.stamp || len(now.Files) == 0 {
		return ErrPreviewStale
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	told, err := rw.RewindFiles(ctx, p.checkpoint)
	r.Skipped = max(now.Skipped, told.Skipped)
	if agent.IsUndelivered(err) {
		r.Files, r.FilesErr = RollbackFailed, err
		return nil
	}
	if err == nil {
		// Asked again, the Agent finds nothing left to restore.
		var after *FilePreview
		if after, _, err = w.previewFiles(id, p, nil); err == nil && after == nil {
			err = agent.ErrNoCheckpoint
		}
		if err == nil {
			r.Files = RollbackDone
			for _, f := range after.Files {
				r.Files, r.Left = RollbackPartial, append(r.Left, f.Path)
			}
			r.Restored = max(len(now.Files)-len(r.Left), 0)
		}
	}
	if err != nil {
		r.Files, r.FilesErr = RollbackUnknown, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sessions[id] == s && w.load(id, s) == nil {
		w.addMarker(id, s, model.Marker{Kind: model.FilesRestored, From: p.Seq, Files: r.Restored, Skipped: r.Skipped + len(r.Left), Stopped: r.Files == RollbackUnknown, At: w.now()})
	}
	return nil
}

// noteChanges notes when m, or a subagent in it, last changed each file.
func noteChanges(at map[string]time.Time, workspace string, m model.Message) {
	if m.Tool != nil {
		for _, c := range m.Tool.Changes {
			for _, p := range []string{c.Path, c.MovedTo} {
				if p == "" {
					continue
				}
				if k := fileKey(absIn(workspace, p)); m.FinishedAt.After(at[k]) {
					at[k] = m.FinishedAt
				}
			}
		}
	}
	for _, c := range m.Children {
		noteChanges(at, workspace, c)
	}
}

func absIn(workspace, path string) string {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspace, path)
	}
	return filepath.Clean(path)
}

func shownIn(workspace, abs string) string {
	if rel, err := filepath.Rel(workspace, abs); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return abs
}

// fileKey is what paths of the same file have in common.
func fileKey(abs string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(abs)
	}
	return abs
}

// fileState is what a file is now, to tell whether it changes, and when it
// last did.
func fileState(path string) (string, time.Time) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "absent", time.Time{}
		}
		return err.Error(), time.Time{}
	}
	state := []any{fi.Mode(), fi.Size(), fi.ModTime().UnixNano()}
	if fi.Mode().IsRegular() && fi.Size() <= hashedSize {
		if f, err := os.Open(path); err == nil {
			h := sha256.New()
			_, err = io.Copy(h, f)
			f.Close()
			state = append(state, h.Sum(nil), err)
		}
	}
	return stampOf(state...), fi.ModTime()
}
