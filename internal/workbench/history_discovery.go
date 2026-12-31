package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// Why a native session cannot be imported, besides the errors of an
// agent.HistoryProvider.
var (
	// ErrNativeIDForm: what was typed is no native session's ID, as a path.
	ErrNativeIDForm = errors.New("not the ID of a native session")
	// ErrHistoryRunning: a turn runs in the native session. It can be looked
	// at, and imported once it is idle.
	ErrHistoryRunning = errors.New("the native session is running elsewhere")
	// ErrHistorySuspected: sessions of other Agents have an equal native ID,
	// and the user has not said that they are not the same.
	ErrHistorySuspected = errors.New("the native session may be another session's already")
)

// HistoryManagedError says that a session, SessionID, has or had the native
// session.
type HistoryManagedError = store.ManagedError

const (
	// historyListPage is about how many native sessions are asked for at once.
	historyListPage = 50
	// maxNativeID is the most bytes of a native ID that is taken for one.
	maxNativeID = 512
)

// HistoryDiscovery finds the native sessions of one workspace and Agent at a
// time that aibo does not manage yet, and previews them. It is one window's,
// and safe for concurrent use. It asks an Agent only when told to (Select,
// More, Preview), stores nothing, and changes no session.
//
// Its methods return at once. What they find is in State, never something of
// a source or a preview since left: a window that shows only that shows
// nothing out of date.
type HistoryDiscovery struct {
	w       *Workbench
	changed func()

	// mu is never held while calling the workbench, an Agent or changed.
	mu     sync.Mutex
	closed bool
	state  HistoryState
	source *historySource
	// cancelSource and cancelPreview end what runs for the source selected
	// and for the preview. Called holding mu, so that whoever holds it and
	// finds its context alive is not out of date.
	cancelSource, cancelPreview context.CancelFunc
}

// HistoryChoice is whose native sessions to look for.
type HistoryChoice struct {
	WorkspaceID string
	Agent       agent.Kind
	// Archived includes the archived ones, where the Agent can.
	Archived bool
}

// HistoryState is what a HistoryDiscovery found so far. Its values are not to
// be changed.
type HistoryState struct {
	// Choice is the source selected, the zero one for none.
	Choice HistoryChoice
	// Support is what the Agent offers, once it is known. Without List, only
	// Preview finds a session, by its ID.
	Support agent.HistorySupport
	// Candidates are the sessions to choose from, the most recently active
	// first, those of an unknown time last.
	Candidates []HistoryCandidate
	// Loading is set while the source is asked. More is set until its list
	// ended, also after an error: More tries again where it broke off.
	Loading, More bool
	// Err is why the source could not be asked, or its list broke off.
	Err error
	// Preview is of the session being looked at.
	Preview HistoryPreviewState
}

// HistoryCandidate is a native session that no session is known to have.
type HistoryCandidate struct {
	Session agent.HistorySession
	// Suspected are the sessions that may have it (model.NativeMatches).
	Suspected []string
}

// historySource is what a selection reads from. Only its context is used
// before HistoryState.Support is set, and cursor and seen only by the one
// listing that HistoryState.Loading stands for.
type historySource struct {
	ctx      context.Context
	choice   HistoryChoice
	provider agent.HistoryProvider
	path     string
	dirs     []string // historyDirs(path)
	archived bool

	cursor agent.HistoryCursor
	seen   map[agent.HistoryCursor]bool
}

// DiscoverHistory returns a HistoryDiscovery with nothing selected. changed is
// called after its State changed by itself, from any goroutine, and must not
// block. The caller closes it.
func (w *Workbench) DiscoverHistory(changed func()) *HistoryDiscovery {
	return &HistoryDiscovery{w: w, changed: changed}
}

// State is what is known now.
func (d *HistoryDiscovery) State() HistoryState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state
	st.Candidates = slices.Clone(st.Candidates)
	return st
}

// Select asks a source for its first candidates, leaving the one before.
// Selecting the same again asks it anew.
func (d *HistoryDiscovery) Select(c HistoryChoice) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.leave()
	ctx, cancel := context.WithCancel(context.Background())
	src := &historySource{ctx: ctx, choice: c, seen: map[agent.HistoryCursor]bool{}}
	d.source, d.cancelSource = src, cancel
	d.state = HistoryState{Choice: c, Loading: true}
	go d.run(ctx, func(ctx context.Context) {
		support, err := d.w.openHistorySource(ctx, src)
		listed := err == nil && support.List
		if d.update(ctx, func(st *HistoryState) {
			st.Support, st.Err, st.Loading, st.More = support, err, listed, listed
		}) && listed {
			d.list(ctx, src)
		}
	})
}

// More asks for further candidates, unless the source is being asked or has
// none.
func (d *HistoryDiscovery) More() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.state.Loading || !d.state.More {
		return
	}
	src := d.source
	d.state.Loading, d.state.Err = true, nil
	go d.run(src.ctx, func(ctx context.Context) { d.list(ctx, src) })
}

// Cancel leaves the source, the preview with it: nothing is selected then.
func (d *HistoryDiscovery) Cancel() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leave()
}

// Close cancels, for good.
func (d *HistoryDiscovery) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leave()
	d.closed = true
}

// leave ends what runs and forgets what was found. d.mu is held.
func (d *HistoryDiscovery) leave() {
	d.leavePreview()
	if d.cancelSource != nil {
		d.cancelSource()
	}
	d.source, d.cancelSource, d.state = nil, nil, HistoryState{}
}

// run does work until it is done, parent is canceled or the workbench closes,
// which waits for it.
func (d *HistoryDiscovery) run(parent context.Context, work func(context.Context)) {
	w := d.w
	w.mu.Lock()
	if w.closing {
		w.mu.Unlock()
		return
	}
	w.pumps.Add(1)
	w.mu.Unlock()
	defer w.pumps.Done()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-w.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	work(ctx)
}

// update changes the state, unless ctx, of the work that found the change,
// has ended: the window has left it. It reports whether it did.
func (d *HistoryDiscovery) update(ctx context.Context, change func(*HistoryState)) bool {
	d.mu.Lock()
	current := ctx.Err() == nil
	if current {
		change(&d.state)
	}
	d.mu.Unlock()
	if current && d.changed != nil {
		d.changed()
	}
	return current
}

// list asks for pages until one has a new candidate, or the list ends.
func (d *HistoryDiscovery) list(ctx context.Context, src *historySource) {
	for done := false; !done; {
		found, next, err := d.w.historyCandidates(ctx, src)
		if !d.update(ctx, func(st *HistoryState) {
			if err != nil {
				st.Loading, st.Err, done = false, err, true
				return
			}
			added := st.add(found)
			src.cursor, src.seen[next] = next, true
			st.More = next != ""
			done = added || !st.More
			st.Loading = !done
		}) {
			return
		}
	}
}

// add merges candidates in, and reports whether any is new. A source may tell
// one again, on a later page, when it was active meanwhile.
func (st *HistoryState) add(found []HistoryCandidate) bool {
	added := false
	for _, c := range found {
		if !slices.ContainsFunc(st.Candidates, func(old HistoryCandidate) bool { return old.Session.ID == c.Session.ID }) {
			st.Candidates, added = append(st.Candidates, c), true
		}
	}
	slices.SortStableFunc(st.Candidates, func(x, y HistoryCandidate) int { return y.Session.ActiveAt.Compare(x.Session.ActiveAt) })
	return added
}

// openHistorySource finds out what src is to be read with, and what that
// offers.
func (w *Workbench) openHistorySource(ctx context.Context, src *historySource) (agent.HistorySupport, error) {
	w.mu.Lock()
	ws, ok := w.workspace(src.choice.WorkspaceID)
	w.mu.Unlock()
	if !ok || ws.Removed {
		return agent.HistorySupport{}, ErrNoSuchWorkspace
	}
	if ws.Missing {
		return agent.HistorySupport{}, ErrWorkspaceMissing
	}
	a := w.agent(src.choice.Agent)
	if a == nil {
		return agent.HistorySupport{}, ErrUnknownAgent
	}
	provider, ok := agent.HistoryOf(a)
	if !ok {
		return agent.HistorySupport{}, agent.ErrHistoryUnsupported
	}
	support, err := provider.HistorySupport(ctx, ws.Path)
	if err != nil {
		return agent.HistorySupport{}, err
	}
	if !support.Read {
		// What it may list cannot be imported.
		return support, agent.ErrHistoryUnsupported
	}
	src.provider, src.path, src.dirs = provider, ws.Path, historyDirs(ws.Path)
	src.archived = src.choice.Archived && support.Archived
	return support, nil
}

// historyCandidates reads the next page of src, and leaves out what cannot be
// imported or is managed already.
func (w *Workbench) historyCandidates(ctx context.Context, src *historySource) ([]HistoryCandidate, agent.HistoryCursor, error) {
	page, err := src.provider.ListHistory(ctx, agent.HistoryQuery{Workspace: src.path, Archived: src.archived, Cursor: src.cursor, Limit: historyListPage})
	if err != nil {
		return nil, "", err
	}
	if page.Next != "" && src.seen[page.Next] {
		return nil, "", fmt.Errorf("%w: the list repeats its pages", agent.ErrHistoryInterrupted)
	}
	var out []HistoryCandidate
	unfit, managed := 0, 0
	for _, s := range page.Sessions {
		if !nativeIDForm(s.ID) || s.Source.Agent != src.choice.Agent || !isOneOf(src.dirs, s.Workspace) || s.Archived && !src.archived {
			unfit++
			continue
		}
		found, err := w.st.FindNative(model.NativeRef{Source: s.Source, ID: s.ID})
		if err != nil {
			return nil, "", err
		}
		if found.Bound != "" {
			managed++
			continue
		}
		out = append(out, HistoryCandidate{Session: s, Suspected: found.Suspected})
	}
	// Counts only: titles and directories are the user's.
	w.log.Info("native sessions listed", "agent", string(src.choice.Agent), "candidates", len(out), "managed", managed, "unfit", unfit)
	return out, page.Next, nil
}

// nativeIDForm reports whether id can be a native session's ID. IDs are the
// Agents' to make up, so it refuses only what could be taken for a path, or
// is no text.
func nativeIDForm(id string) bool {
	switch {
	case id == "", len(id) > maxNativeID, !utf8.ValidString(id), strings.ContainsFunc(id, unicode.IsControl):
		return false
	case id == ".", id == "..", strings.HasPrefix(id, "~"), strings.ContainsAny(id, `/\`):
		return false
	case len(id) > 1 && id[1] == ':' && (id[0]|0x20) >= 'a' && (id[0]|0x20) <= 'z':
		return false // a Windows drive
	}
	return true
}

// historyDirs are the paths that mean the workspace: its own, and where its
// links lead, as Agents may tell it.
func historyDirs(workspace string) []string {
	dirs := []string{filepath.Clean(workspace)}
	if real, err := filepath.EvalSymlinks(workspace); err == nil && real != dirs[0] {
		dirs = append(dirs, real)
	}
	return dirs
}

// isOneOf reports whether told, a directory out of a native session's record,
// is one of dirs: not one within them, nor another worktree. It compares text
// only. Looking up a path from a record could reach another machine, as
// \\host\share does.
func isOneOf(dirs []string, told string) bool {
	windows := runtime.GOOS == "windows"
	if windows {
		if share, ok := strings.CutPrefix(told, `\\?\UNC\`); ok {
			told = `\\` + share
		} else {
			told = strings.TrimPrefix(told, `\\?\`)
		}
	}
	if !filepath.IsAbs(told) {
		return false
	}
	told = filepath.Clean(told)
	return slices.ContainsFunc(dirs, func(dir string) bool { return dir == told || windows && strings.EqualFold(dir, told) })
}
