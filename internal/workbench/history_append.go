package workbench

import (
	"context"
	"errors"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// What the user can do about a HistoryCheck. Each reads the native session
// again, and does nothing unless it finds what the user was shown.

var (
	// ErrHistoryChoice: the check did not find what the operation is for.
	ErrHistoryChoice = errors.New("the check offers no such choice")

	errHistoryUnsaved = errors.New("messages of the session are not saved, and would be lost")
)

// HistoryHeldError is why a native session was not resumed, and what was to be
// sent in it was not: the user has to look at Check first. A message sent waits
// in the outbox (RetryPendingAsync), one of the queue at its head (ResumeQueue).
type HistoryHeldError struct{ Check *HistoryCheck }

func (e *HistoryHeldError) Error() string {
	s := "the native session is not resumed: its history is " + string(e.Check.Outcome)
	if e.Check.Err != nil {
		s += ": " + e.Check.Err.Error()
	}
	return s
}

func (e *HistoryHeldError) Unwrap() error { return e.Check.Err }

// HistoryAppended is what AppendHistory did.
type HistoryAppended struct {
	// From and To are the new messages, 0 when only markers or results came.
	From, To int
	// Kept are messages left as they were though they changed in the native
	// history: a reference covers them.
	Kept []int
}

// AppendHistory adds what a check found new (HistoryAdded) to its session, all
// or nothing, and moves its boundary. The session's messages keep their
// numbers, it its title, and references what they show. ErrHistoryStale means
// that the session or its native session changed since: check again.
//
// It waits for the Agent, as CheckHistory does. A native session running is let
// go of, as it does not know what was added: the next message resumes it.
func (w *Workbench) AppendHistory(ctx context.Context, c *HistoryCheck) (HistoryAppended, error) {
	if c.Outcome != HistoryAdded {
		return HistoryAppended{}, ErrHistoryChoice
	}
	var out HistoryAppended
	var native agent.Session
	_, err := w.compareNative(ctx, c.SessionID, checkAsked, func(b *boundHistory) error {
		if !c.same(b.check) {
			return ErrHistoryStale
		}
		var err error
		out, native, err = w.append(b)
		return err
	})
	if native != nil {
		native.Close()
	}
	if err != nil {
		return HistoryAppended{}, err
	}
	w.log.Info("native history appended", "session", c.SessionID, "from", out.From, "to", out.To, "kept", len(out.Kept))
	w.notify(Change{SessionID: c.SessionID})
	return out, nil
}

// same reports whether a later check found the same, of the native session (its
// Version covers more than the Boundary) and of the session.
func (c *HistoryCheck) same(now *HistoryCheck) bool {
	return now.Outcome == c.Outcome && now.NativeID == c.NativeID && now.Version == c.Version && now.Boundary == c.Boundary && now.mark == c.mark
}

// append stores what is new, and the mark after it, in one transaction: the
// mark is not moved before. The store refuses when the mark is not the one the
// user's check left. It returns the native session let go of, if any,
// for the caller to close once w.mu, which is held, is released.
func (w *Workbench) append(b *boundHistory) (HistoryAppended, agent.Session, error) {
	s, c, n := b.s, b.check, b.tail
	id := c.SessionID
	switch {
	case s.unsaved:
		return HistoryAppended{}, nil, &Failure{StepSave, errHistoryUnsaved}
	case s.native != nil && len(s.backgroundCommands) > 0:
		return HistoryAppended{}, nil, ErrTurnRunning // letting go would end them
	}
	done, err := w.st.AppendHistory(id, store.HistoryAppend{From: c.mark, History: importedHistory(n.Messages, n.Markers, n.Gaps, n.Summaries),
		Updated: n.Updated, Boundary: string(n.Boundary), Version: c.Version, At: w.now(), ActiveAt: c.Session.ActiveAt})
	switch {
	case errors.Is(err, store.ErrHistoryMoved):
		return HistoryAppended{}, nil, ErrHistoryStale
	case errors.Is(err, store.ErrHistoryUnplaced):
		// It will not do the next time either: it is a conflict from now on.
		s.unplaced = c.Boundary
		return HistoryAppended{}, nil, ErrHistoryUnlocated
	case err != nil:
		return HistoryAppended{}, nil, err
	}
	out := HistoryAppended{Kept: done.Kept}
	if done.Mark.LastSeq > c.mark.LastSeq {
		out.From, out.To = c.mark.LastSeq+1, done.Mark.LastSeq
	}
	var native agent.Session
	if s.native != nil {
		native = w.detach(id, s)
	}
	// Read again from the store when next asked for.
	s.msgs, s.markers, s.turns, s.items = nil, nil, nil, nil
	s.sizes, s.content, s.loaded = nil, MessageBytes{}, false
	if c.Session.ActiveAt.After(s.info.ActiveAt) {
		s.info.ActiveAt = c.Session.ActiveAt
	}
	if held := (*HistoryHeldError)(nil); errors.As(s.err, &held) {
		s.err = nil
	}
	return out, native, nil
}

// SnapshotHistory saves the native history a check found in conflict with its
// session (HistoryConflict) as a session of its own, beside it. That one can
// only be read, and is not bound to the native session. Every call makes one.
func (w *Workbench) SnapshotHistory(ctx context.Context, c *HistoryCheck) (model.Session, error) {
	if c.Outcome != HistoryConflict {
		return model.Session{}, ErrHistoryChoice
	}
	var x model.Session
	err := errWorkbenchClosing
	w.whileOpen(ctx, func(ctx context.Context) {
		var h *historyReading
		if _, err = w.compareNative(ctx, c.SessionID, checkAsked, func(b *boundHistory) error {
			if !c.same(b.check) {
				return ErrHistoryStale
			}
			h = b.reading
			return nil
		}); err == nil {
			x, err = w.addImport(ctx, h, importAs{snapshot: true})
		}
	})
	return x, err
}

// historyAccepted is a check the user chose to go on in spite of.
type historyAccepted struct {
	native   string
	outcome  HistoryCheckOutcome
	boundary HistoryBoundary
}

func (c *HistoryCheck) accepted() historyAccepted {
	return historyAccepted{c.NativeID, c.Outcome, c.Boundary}
}

// ContinueHistory notes that the user wants to go on in the native session
// though the Agent's context may differ from the session (HistoryConflict), or
// that cannot be told (HistoryUnreadable). It sends nothing: whatever resumes
// the native session next does so, unless a check then finds something else.
// It holds for that one time, and leaves the messages and the boundary.
func (w *Workbench) ContinueHistory(c *HistoryCheck) error {
	if c.Outcome != HistoryConflict && c.Outcome != HistoryUnreadable {
		return ErrHistoryChoice
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[c.SessionID]
	switch {
	case s == nil:
		return ErrNoSuchSession
	case importedReadOnly(s.info):
		return ErrImportedReadOnly
	case s.info.NativeID() != c.NativeID:
		return ErrHistoryStale
	}
	s.accepted = c.accepted()
	return nil
}

// checkBeforeResume compares an imported session with its native one before
// that is resumed. Its error, a *HistoryHeldError when it is for the user to
// decide, keeps it from being resumed. A native session of which aibo has no
// boundary, as one its Agent began anew, is resumed as any other session's.
// w.mu is not held.
func (w *Workbench) checkBeforeResume(id string) error {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || s.info.Import == nil || s.info.NativeID() == "" {
		w.mu.Unlock()
		return nil
	}
	mark, err := w.st.HistoryMark(id)
	native := s.info.NativeID()
	w.mu.Unlock()
	if err != nil {
		return err
	}
	if mark.NativeID != native {
		return nil
	}
	accepted := false
	c, err := w.compareNative(context.Background(), id, checkResuming, func(b *boundHistory) error {
		accepted = b.s.accepted == b.check.accepted()
		return nil
	})
	if err != nil {
		return err
	}
	if c.Outcome == HistoryCurrent || accepted {
		return nil
	}
	return &HistoryHeldError{Check: c}
}

// markTurn moves an imported session's boundary past the turn of aibo's that
// just completed. When that cannot be done now, as when the Agent has not
// written it all yet or the next turn runs, a later turn's end or check does.
func (w *Workbench) markTurn(id string) {
	w.compareNative(context.Background(), id, checkEnded, nil)
}
