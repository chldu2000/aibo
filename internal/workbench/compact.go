package workbench

import (
	"context"

	"github.com/chldu2000/aibo/internal/model"
)

// Compact asks the session's Agent to compact its context, as a turn of
// its own, starting or resuming its native session first if none runs.
func (w *Workbench) Compact(id string) error {
	rest, err := w.acceptCompact(id)
	if err != nil {
		return err
	}
	return rest()
}

// CompactAsync is Compact without waiting for the native session to
// start (SendMessageAsync): only when it returns nil, done, if not nil,
// is called from another goroutine with what Compact would have
// returned.
func (w *Workbench) CompactAsync(id string, done func(error)) error {
	rest, err := w.acceptCompact(id)
	if err != nil {
		return err
	}
	inBackground(rest, done)
	return nil
}

// acceptCompact checks the session can compact, marks it running, and
// returns the rest: starting its native session if none runs, and
// compacting.
func (w *Workbench) acceptCompact(id string) (func() error, error) {
	w.mu.Lock()
	s, ok := w.sessions[id]
	switch {
	case !ok:
		w.mu.Unlock()
		return nil, ErrNoSuchSession
	case w.closing:
		w.mu.Unlock()
		return nil, errWorkbenchClosing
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
	if ws, _ := w.workspace(s.info.WorkspaceID); ws.Missing {
		w.mu.Unlock()
		return nil, ErrWorkspaceMissing
	}
	if err := w.load(id, s); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	if len(s.msgs) == 0 {
		w.mu.Unlock()
		return nil, ErrNothingToCompact
	}
	record := &model.Turn{ID: newID("t_"), StartedAt: w.now()}
	if err := w.st.BeginTurn(id, *record); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	s.running, s.err, s.items, s.turn = true, nil, map[string]int{}, record.ID
	s.record, s.sentSeq = record, 0
	s.halt, s.stopped, s.handing, s.stopAsked, s.steerable = NotPaused, false, true, false, false
	native, turn := s.native, s.turn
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
		if err := native.Compact(context.Background()); err != nil {
			w.fail(id, turn, StepCompact, err)
			return err
		}
		w.handed(id, turn, native)
		return nil
	}, nil
}
