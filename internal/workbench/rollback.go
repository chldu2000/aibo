package workbench

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Going back to before a turn, in the session itself: its Agent's context,
// its files, or both. The messages gone back over stay where they are, for
// the references to them, and a marker says they are out of the context.
//
// The context goes back in the native session where the Agent can do that and
// shows that it did; anywhere else, the session goes on in a native session
// forked at the turn before. The files are the Agent's own to restore, from
// the checkpoints it kept: aibo keeps none. The two succeed or fail apart.

// Errors of going back, which the shell words for the user.
var (
	// ErrRollingBack: the session is going back just now.
	ErrRollingBack = errors.New("the session is going back to an earlier turn")
	// ErrRolledBack: the turn is out of the context already.
	ErrRolledBack = errors.New("the turn is no longer in the context")
	// ErrPreviewStale: what the user confirmed is no longer what would be
	// done: the session or the files changed since.
	ErrPreviewStale = errors.New("the session or its files changed since the preview")
)

// rollbackTimeout is how long the Agent may take to answer each request.
const rollbackTimeout = time.Minute

// RollbackPreview is what going back to before the turn that the message Seq
// began would do.
type RollbackPreview struct {
	Seq int
	// Turns leave the context, in order: the turn itself and those after it.
	Turns []RolledTurn
	// Context is why the context cannot go back, nil when it can. A fork from
	// there (EditResend) can be made just then too.
	Context error
	// After is the last message to stay in the context, where ForkFrom can
	// begin, 0 when the context would be empty or cannot go back.
	After int
	// Files is what the Agent can restore, nil when it kept no checkpoint of
	// the turn; FilesErr why that could not be found out.
	Files    *FilePreview
	FilesErr error
	// Blocked is why the session cannot go back now, as while a turn runs or
	// messages are queued. The files were then not looked at.
	Blocked error

	context string // what the context's part was made of
}

// RolledTurn is a turn that leaves the context, by its user message.
type RolledTurn struct {
	Seq      int
	Text     string
	Messages int
}

// RollbackChoice is what of the preview the user confirmed.
type RollbackChoice struct{ Context, Files bool }

// RollbackOutcome is what became of one part of going back.
type RollbackOutcome string

const (
	// RollbackNotAsked: the user did not choose it.
	RollbackNotAsked RollbackOutcome = ""
	RollbackDone     RollbackOutcome = "done"
	// RollbackPartial: some files still differ from the checkpoint.
	RollbackPartial RollbackOutcome = "partial"
	// RollbackFailed: nothing changed.
	RollbackFailed RollbackOutcome = "failed"
	// RollbackUnknown: whether it was done cannot be told.
	RollbackUnknown RollbackOutcome = "unknown"
	// RollbackSkipped: not tried, as the files, which go first, were not
	// restored.
	RollbackSkipped RollbackOutcome = "skipped"
)

// RollbackResult is what became of each part, with why it was not done.
type RollbackResult struct {
	Context, Files       RollbackOutcome
	ContextErr, FilesErr error
	// Restored counts the files put back, Left names those that still
	// differ, and Skipped counts those the Agent said it could not restore.
	Restored int
	Left     []string
	Skipped  int
}

// Whole reports whether all that was asked was done.
func (r RollbackResult) Whole() bool {
	ok := func(o RollbackOutcome) bool { return o == RollbackNotAsked || o == RollbackDone }
	return ok(r.Context) && ok(r.Files)
}

// left reports whether the message seq was gone back over. s is loaded, w.mu
// held.
func (s *session) left(seq int) bool {
	return slices.ContainsFunc(s.markers, func(m model.Marker) bool {
		return m.Kind == model.RolledBack && m.From <= seq && seq <= m.AfterSeq
	})
}

// standing are the session's markers but for those gone back over since. s
// is loaded, w.mu held.
func (s *session) standing() []model.Marker {
	var out []model.Marker
	for i, m := range s.markers {
		if !slices.ContainsFunc(s.markers[i+1:], func(back model.Marker) bool {
			return back.Kind == model.RolledBack && back.From <= m.AfterSeq
		}) {
			out = append(out, m)
		}
	}
	return out
}

// checkpoint is the checkpoint of the files from before a turn, "" when the
// native session has none: one kept by an earlier native session is not its
// to restore. w.mu is held.
func (s *session) checkpoint(sp turnSpan) string {
	if sp.turn.CheckpointSession == "" || sp.turn.CheckpointSession != s.info.NativeID() || s.left(sp.first) || s.info.Temporary {
		return ""
	}
	return sp.turn.Checkpoint
}

// rollbackPlan is how a session goes back to before a turn.
type rollbackPlan struct {
	RollbackPreview
	first, last turnSpan // the first turn to leave, and the last to stay
	fresh       bool     // none stays: the context is empty
	native      string   // the native session
	checkpoint  string
	workspace   string
	// changed are when the turns that leave changed files, by fileKey.
	changed map[string]time.Time
}

// planRollback says how the session goes back to before the turn seq began.
// w.mu is held.
func (w *Workbench) planRollback(id string, s *session, seq int) (rollbackPlan, error) {
	spans, err := w.spans(id, s)
	if err != nil {
		return rollbackPlan{}, err
	}
	i := slices.IndexFunc(spans, func(sp turnSpan) bool { return sp.user == seq })
	if seq == 0 || i < 0 {
		return rollbackPlan{}, ErrNoForkPoint
	}
	if s.left(seq) {
		return rollbackPlan{}, ErrRolledBack
	}
	ws, _ := w.workspace(s.info.WorkspaceID)
	p := rollbackPlan{first: spans[i], native: s.info.NativeID(), checkpoint: s.checkpoint(spans[i]), workspace: ws.Path}
	p.Seq = seq
	p.last, p.fresh, p.Context = w.beforeTurn(s, spans, i)
	at := map[string]int{}
	for _, sp := range spans[i:] {
		if sp.last != 0 {
			at[sp.turn.ID] = len(p.Turns)
			p.Turns = append(p.Turns, RolledTurn{Seq: sp.user})
		}
	}
	p.changed = map[string]time.Time{}
	for _, m := range s.msgs {
		k, ok := at[m.TurnID]
		if !ok {
			continue
		}
		p.Turns[k].Messages++
		if m.Seq == p.Turns[k].Seq {
			p.Turns[k].Text = defaultTitle(m.Text)
			if m.Command != nil {
				p.Turns[k].Text = defaultTitle("/" + m.Command.Name + " " + m.Text)
			}
		}
		noteChanges(p.changed, p.workspace, m)
	}
	if p.Context == nil && !p.fresh {
		p.After = p.last.last
	}
	// Not the native session's ID, which one just forked may tell only later:
	// what replaces it leaves a marker.
	p.context = fmt.Sprint(s.msgs[len(s.msgs)-1].Seq, len(s.markers), p.last.turn.NativeSession, p.last.turn.Boundary, p.fresh, p.Context)
	p.Blocked = w.rollbackBlocked(s, ws)
	return p, nil
}

// rollbackBlocked is why the session cannot go back now, or nil. w.mu is
// held.
func (w *Workbench) rollbackBlocked(s *session, ws model.Workspace) error {
	switch {
	case w.closing:
		return errWorkbenchClosing
	case s.info.Temporary || s.info.ReadOnly:
		return ErrReadOnlySession
	case s.rolling:
		return ErrRollingBack
	case s.busy() || s.handing || len(w.pending(s)) > 0:
		return ErrTurnRunning
	case s.resumeFailed != nil:
		return ErrNeedsRecovery
	case len(s.queue) > 0:
		return ErrQueueReset
	case s.info.Goal.Open():
		return ErrGoalOpen
	case ws.Missing:
		return ErrWorkspaceMissing
	}
	if w.ready != nil {
		return w.ready(s.info.Agent)
	}
	return nil
}

// PreviewRollback tells what going back to before the turn that the user
// message seq began would do. It changes nothing, but may start the native
// session to ask it for the files, and wait for that.
func (w *Workbench) PreviewRollback(id string, seq int) (RollbackPreview, error) {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return RollbackPreview{}, ErrNoSuchSession
	}
	p, err := w.planRollback(id, s, seq)
	w.mu.Unlock()
	if err != nil {
		return RollbackPreview{}, err
	}
	if p.Blocked == nil {
		p.Files, _, p.FilesErr = w.previewFiles(id, p, func() error {
			ws, _ := w.workspace(s.info.WorkspaceID)
			return w.rollbackBlocked(s, ws)
		})
	}
	return p.RollbackPreview, nil
}

// RollBack goes back as the user confirmed on a preview, which must still
// hold (ErrPreviewStale). An error says that nothing was done; the result,
// what became of each part. The files go first: the native session that kept
// them is left when the context forks, and when they are not restored the
// context stays too. Not done whole, nothing queued goes on by itself.
func (w *Workbench) RollBack(id string, seen RollbackPreview, c RollbackChoice) (RollbackResult, error) {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return RollbackResult{}, ErrNoSuchSession
	}
	p, err := w.planRollback(id, s, seen.Seq)
	switch {
	case errors.Is(err, ErrRolledBack):
		err = ErrPreviewStale
	case err != nil:
	case p.Blocked != nil:
		err = p.Blocked
	case p.context != seen.context || c.Files && seen.Files == nil:
		err = ErrPreviewStale
	case c.Context:
		err = p.Context
	}
	if err != nil || !c.Context && !c.Files {
		w.mu.Unlock()
		return RollbackResult{}, err
	}
	s.rolling = true
	w.mu.Unlock()
	w.notify(Change{SessionID: id})

	var r RollbackResult
	done := func() {
		w.mu.Lock()
		s.rolling = false
		if err == nil {
			s.halt = NotPaused
			if !r.Whole() {
				s.halted(PausedRollback)
			}
		}
		s.lastActive = w.now()
		w.retire(id, s)
		w.mu.Unlock()
		w.notify(Change{SessionID: id})
	}
	if c.Files {
		if err = w.restoreFiles(id, s, p, seen.Files, &r); err != nil {
			done()
			return RollbackResult{}, err
		}
	}
	switch {
	case !c.Context:
	case c.Files && r.Files != RollbackDone:
		r.Context = RollbackSkipped
	default:
		r.Context, r.ContextErr = w.rollContext(id, s, p)
	}
	done()
	w.log.Info("session went back", "session", id, "turns", len(p.Turns), "context", string(r.Context), "files", string(r.Files), "restored", r.Restored, "left", len(r.Left))
	for _, err := range []error{r.ContextErr, r.FilesErr} {
		if err != nil {
			w.log.Warn("going back", "session", id, "error", err.Error())
		}
	}
	return r, nil
}

// rollContext takes the context back to before p.first.
func (w *Workbench) rollContext(id string, s *session, p rollbackPlan) (RollbackOutcome, error) {
	if p.fresh {
		w.mu.Lock()
		native := w.detach(id, s)
		err := w.recordRollback(id, s, p, true, nil)
		w.mu.Unlock()
		if native != nil {
			native.Close()
		}
		if err != nil {
			return RollbackFailed, err
		}
		return RollbackDone, nil
	}
	reverted, failed := w.revert(id, s, p)
	if reverted {
		w.mu.Lock()
		err := w.recordRollback(id, s, p, false, nil)
		w.mu.Unlock()
		if err != nil {
			return RollbackUnknown, err // done, and not kept
		}
		return RollbackDone, nil
	}
	err := w.forkInPlace(id, s, p)
	switch {
	case err == nil:
		return RollbackDone, nil
	case failed != nil && !agent.IsUndelivered(failed):
		return RollbackUnknown, errors.Join(failed, err)
	}
	return RollbackFailed, errors.Join(failed, err)
}

// revert has the native session itself go back, if its Agent can and the
// turns are all its own. An error that is not undelivered leaves unknown
// whether it did.
func (w *Workbench) revert(id string, s *session, p rollbackPlan) (bool, error) {
	before := p.first.turn.NativeID
	if before == "" {
		before = p.first.turn.Boundary
	}
	if !agent.CanRevert(w.agent(s.info.Agent)) || before == "" || p.native == "" || p.last.turn.NativeSession != p.native {
		return false, nil
	}
	native, err := w.connect(id, nil)
	if err != nil {
		return false, agent.Undelivered(err)
	}
	r, ok := native.(agent.Reverter)
	if !ok {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	if err := r.Revert(ctx, agent.RevertPoint{Before: before, Keep: p.last.turn.Boundary}); err != nil {
		w.log.Info("native session not reverted, forking instead", "session", id, "undelivered", agent.IsUndelivered(err), "error", err.Error())
		return false, err
	}
	return true, nil
}

// forkInPlace has the session go on in a native session forked right after
// p.last. It is started at once: only when the Agent has made it is the one
// before left. On an error the session is as it was.
func (w *Workbench) forkInPlace(id string, s *session, p rollbackPlan) error {
	at := agent.ForkPoint{NativeID: p.last.turn.NativeSession, Boundary: p.last.turn.Boundary}
	w.mu.Lock()
	for s.starting != nil {
		ch := s.starting
		w.mu.Unlock()
		<-ch
		w.mu.Lock()
	}
	started := make(chan struct{})
	s.starting = started
	defer func() {
		w.mu.Lock()
		s.starting = nil
		w.mu.Unlock()
		close(started)
	}()
	old := w.detach(id, s)
	info := s.info
	info.Rules, info.ReadDirs = slices.Clone(info.Rules), slices.Clone(info.ReadDirs)
	info.NativeIDs, info.NextFork = append(slices.Clone(info.NativeIDs), ""), &at
	ws, _ := w.workspace(info.WorkspaceID)
	w.mu.Unlock()
	if old != nil {
		old.Close()
	}
	native, err := w.startNative(id, info, ws, w.agent(info.Agent))
	if err != nil {
		return err
	}
	does := declarations(native)
	w.mu.Lock()
	switch {
	case w.closing:
		err = errWorkbenchClosing
	case w.sessions[id] != s:
		err = ErrNoSuchSession
	default:
		err = w.recordRollback(id, s, p, true, &at)
	}
	if err != nil {
		w.mcp.Revoke(id)
		w.mu.Unlock()
		native.Close()
		return err
	}
	s.connected(native, does)
	s.lastActive = w.now()
	w.pumps.Add(1)
	w.mu.Unlock()
	go w.pump(id, native)
	return nil
}

// recordRollback marks that the context went back: anew, the next native
// session begins at the point at, or empty. w.mu is held.
func (w *Workbench) recordRollback(id string, s *session, p rollbackPlan, anew bool, at *agent.ForkPoint) error {
	if w.sessions[id] != s {
		return ErrNoSuchSession
	}
	if err := w.load(id, s); err != nil {
		return err
	}
	m := model.Marker{Kind: model.RolledBack, From: p.first.first, AfterSeq: s.msgs[len(s.msgs)-1].Seq, At: w.now()}
	if err := w.st.RollBack(id, m, anew, at); err != nil {
		return err
	}
	s.markers = append(s.markers, m)
	if anew {
		s.info.NativeIDs, s.info.NextFork = append(s.info.NativeIDs, ""), at
	}
	s.info.ContextUsed, s.info.ContextSize = 0, 0
	// What failed, and whom it kept from going on, is behind it.
	s.err, s.needsLogin, s.items = nil, false, nil
	return nil
}

// stampOf is a short name for what xs say.
func stampOf(xs ...any) string { return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendln(nil, xs...))) }
