package workbench

import (
	"context"
	"errors"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
)

// Recovery is what the user chose to do with a native session that could
// not be resumed.
type Recovery int

const (
	// FreshWithReference starts a new native session, with a reference
	// of everything before it to the session itself in the composer.
	FreshWithReference Recovery = iota
	// Fresh starts a new native session without it.
	Fresh
	// Later leaves the session read-only for now.
	Later
)

// Recover does what the user chose for a session whose native session
// could not be resumed. A new native session is marked in the session
// (a Reset marker): the session goes on, its Agent's context empty. What
// is queued was written for the context then gone: the queue must be
// cleared first (ErrQueueReset).
func (w *Workbench) Recover(id string, r Recovery) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if s.resumeFailed == nil {
		w.mu.Unlock()
		return nil
	}
	if r == Later {
		s.readOnly = true
		w.mu.Unlock()
		w.notify(Change{SessionID: id})
		return nil
	}
	if len(s.queue) > 0 {
		w.mu.Unlock()
		return ErrQueueReset
	}
	if err := w.load(id, s); err != nil {
		w.mu.Unlock()
		return err
	}
	// An empty native ID: the next start begins a native session anew.
	if err := w.st.AddNativeSession(id, "", w.now()); err != nil {
		w.mu.Unlock()
		return err
	}
	s.info.NativeIDs, s.info.NextFork = append(s.info.NativeIDs, ""), nil
	s.info.ContextUsed, s.info.ContextSize = 0, 0
	w.addMarker(id, s, model.Marker{Kind: model.Reset, At: w.now()})
	w.keepGoal(id, s, nil)
	s.resumeFailed, s.readOnly = nil, false
	hasMessages := len(s.msgs) > 0
	w.mu.Unlock()
	if r == FreshWithReference && hasMessages {
		if _, err := w.ReferenceSession(id, id); err != nil && err != ErrNothingToRef {
			return err
		}
	}
	w.notify(Change{SessionID: id})
	return nil
}

// idleTimeout is how long a session's native session runs without a
// turn before it is stopped, unless Options.IdleTimeout says.
const idleTimeout = 30 * time.Minute

// reapIdle stops the native sessions idle for the timeout: no turn
// running, no approval waiting. They resume when a message comes.
func (w *Workbench) reapIdle() {
	now := w.now()
	var stop []agent.Session
	var ids []string
	w.mu.Lock()
	for id, s := range w.sessions {
		if s.native == nil || s.busy() || len(w.pending(s)) > 0 || now.Sub(s.lastActive) < w.idle {
			continue
		}
		stop, ids = append(stop, w.detach(id, s)), append(ids, id)
	}
	w.mu.Unlock()
	for _, n := range stop {
		n.Close()
	}
	for _, id := range ids {
		w.notify(Change{SessionID: id})
	}
}

// watchIdle reaps idle sessions every tick until the workbench closes.
func (w *Workbench) watchIdle(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			w.reapIdle()
			w.checkWorkspaces()
		case <-w.done:
			return
		}
	}
}

// ErrNothingToRetry is what Retry returns when there is no message to
// send again.
var ErrNothingToRetry = errors.New("no message to retry")

// Retry sends the user message that began the session's last turn again,
// with all it carried, as when the Agent was signed out: it is not recorded
// again. Those steered into the turn are not sent again: the Agent may have
// acted on them. A queue paused stays so after it (ResumeQueue).
func (w *Workbench) Retry(id string) error {
	rest, err := w.acceptRetry(id)
	if err != nil {
		return err
	}
	return rest()
}

// RetryAsync is Retry without waiting for the native session to start
// (SendMessageAsync): only when it returns nil, done, if not nil, is
// called from another goroutine with what Retry would have returned.
func (w *Workbench) RetryAsync(id string, done func(error)) error {
	rest, err := w.acceptRetry(id)
	if err != nil {
		return err
	}
	inBackground(rest, done)
	return nil
}

// acceptRetry checks there is a message to send again, marks the session
// running, and returns the rest: starting its native session if none
// runs, and sending the message again.
func (w *Workbench) acceptRetry(id string) (func() error, error) {
	w.mu.Lock()
	s, ok := w.sessions[id]
	switch {
	case !ok:
		w.mu.Unlock()
		return nil, ErrNoSuchSession
	case importedReadOnly(s.info):
		w.mu.Unlock()
		return nil, ErrImportedReadOnly
	case s.busy():
		w.mu.Unlock()
		return nil, ErrTurnRunning
	case s.resumeFailed != nil:
		w.mu.Unlock()
		return nil, ErrNeedsRecovery
	}
	if w.ready != nil {
		if err := w.ready(s.info.Agent); err != nil {
			w.mu.Unlock()
			return nil, err
		}
	}
	ws, _ := w.workspace(s.info.WorkspaceID)
	if ws.Missing {
		w.mu.Unlock()
		return nil, ErrWorkspaceMissing
	}
	if err := w.load(id, s); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	var last *model.Message
	for i := len(s.msgs) - 1; i >= 0; i-- {
		if s.msgs[i].Kind == model.UserMessage && !s.msgs[i].Steered && !s.msgs[i].Appended {
			last = &s.msgs[i]
			break
		}
	}
	// Gone back over, it is not asked again; imported, aibo never sent it.
	if last == nil || s.left(last.Seq) || s.info.Import != nil && last.TurnID == "" {
		w.mu.Unlock()
		return nil, ErrNothingToRetry
	}
	images, err := w.turnImages(id, last.Attachments)
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	files, ok := turnFiles(last.Mentions, ws.Path, s.info.ReadDirs)
	if !ok {
		w.mu.Unlock()
		return nil, ErrNotReadable
	}
	var cmd *agent.Command
	words := last.Text
	if last.Command != nil {
		c, err := w.invoked(s, last.Command.Name)
		if err == nil && controlled(c) && c.Handling != agent.ByGoal { // sendGoal sent it
			err = w.slashError(s, c.Name) // the Agent's own no longer
		}
		if err != nil {
			w.mu.Unlock()
			return nil, err
		}
		cmd = &c
	} else if slashCommand.MatchString(words) {
		words = " " + words // as deliver sends it
	}
	var briefs []string
	for _, rid := range last.Refs {
		if r, ok := w.refs[rid]; ok {
			briefs = append(briefs, r.Brief)
		}
	}
	text, seq := refs.TurnText(briefs, words), last.Seq
	// The message's turn goes on: what the Agent says now belongs to it.
	record := &model.Turn{ID: last.TurnID, StartedAt: w.now()}
	if record.ID != "" {
		if err := w.st.BeginTurn(id, *record); err != nil {
			w.mu.Unlock()
			return nil, err
		}
	} else {
		// From before turns were kept: it is one from here on.
		record.ID = newID("t_")
		if err := w.st.AdoptTurn(id, *record, seq); err != nil {
			w.mu.Unlock()
			return nil, err
		}
		for i := range s.msgs {
			if m := &s.msgs[i]; m.Seq >= seq && m.TurnID == "" {
				m.TurnID = record.ID
			}
		}
	}
	s.running, s.err, s.items, s.needsLogin = true, nil, s.openItems(), false
	s.since, s.retrying, s.turn = record.StartedAt, nil, newID("t_")
	s.record, s.sentSeq = record, 0
	s.halt, s.stopped, s.handing, s.stopAsked, s.steerable = NotPaused, false, true, false, takesSteering(cmd)
	if cmd != nil {
		s.commandSeq = seq
	}
	native, turn, mode := s.native, s.turn, s.info.CollaborationMode
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return func() error {
		if native == nil {
			var err error
			if native, err = w.connect(id, nil); err != nil {
				w.fail(id, turn, StepStart, err)
				return err
			}
		}
		w.resubmitting(id, turn, seq)
		if err := native.Send(context.Background(), agent.Turn{ID: turn, Text: text, Files: files, Images: images, Command: cmd, CollaborationMode: mode}); err != nil {
			w.fail(id, turn, StepSend, err)
			return err
		}
		w.handover(id, turn, seq, model.Submitted)
		w.handed(id, turn, native)
		return nil
	}, nil
}

// finishRun also retires a superseded connection when the turn fails
// before the Agent can emit TurnEnded. The caller holds w.mu.
func (w *Workbench) finishRun(id string, s *session) {
	w.history.check = true
	s.running, s.commandSeq, s.connecting = false, 0, NotConnecting
	w.turnDue(id, s)
	w.retire(id, s)
	w.awaitSteers(id, s, s.stopped)
}

// retire lets go of a connection superseded while the session was busy,
// once it no longer is. The caller holds w.mu.
func (w *Workbench) retire(id string, s *session) {
	if s.busy() {
		return
	}
	if s.restart && s.native != nil {
		go w.detach(id, s).Close()
	}
	s.restart = false
}

// detach lets go of a session's native session, which the caller closes
// once w.mu is released: from then on the session has none, and its next
// message starts one, with a new token.
func (w *Workbench) detach(id string, s *session) agent.Session {
	n := s.native
	s.native = nil
	s.backgroundCommands = nil
	w.goalAdrift(id, s)
	w.loseSteers(id, s)
	w.commandsGone(id, s)
	w.mcp.Revoke(id)
	return n
}
