package shell

import (
	"context"
	"errors"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Comparing an imported session with its native one (workbench.CheckHistory):
// a dialog the user opens from the session's menu, or from the banner that
// says a message was held back. What it shows is in history_sync_view.go.
// Nothing is added, kept or sent before the user says so there.

// syncStep is what the dialog waits for.
type syncStep int

const (
	syncIdle syncStep = iota
	syncChecking
	syncAppending
	syncSaving
)

// historySync is the dialog. The main thread owns it.
type historySync struct {
	session string
	// check is what was found, nil while it is looked for, or when err says
	// why it was not.
	check *workbench.HistoryCheck
	err   error
	// changed is set when what the user confirmed no longer held: check is a
	// new one.
	changed bool
	step    syncStep
	cancel  context.CancelFunc // of the step, nil when idle
	// sure is set once the user accepts that the context may differ.
	sure bool
	// done is what was added, when no message waited for it.
	done *workbench.HistoryAppended
}

// heldMessage is what waits for the user to look at a check: a message of the
// outbox, or the first of the queue. It is comparable, so that only what the
// user was shown is sent.
type heldMessage struct {
	pending, queued string // IDs, one at most
	text            string
}

func (h heldMessage) any() bool { return h != heldMessage{} }

// snapshotKey is a native history as it was saved beside a session.
type snapshotKey struct {
	session, native string
	boundary        workbench.HistoryBoundary
}

// heldCheck is the check an error says the user has to look at, or nil.
func heldCheck(err error) *workbench.HistoryCheck {
	var held *workbench.HistoryHeldError
	if errors.As(err, &held) {
		return held.Check
	}
	return nil
}

// sayHeld words why a native session was not resumed.
func (s *Shell) sayHeld(c *workbench.HistoryCheck) string {
	switch c.Outcome {
	case workbench.HistoryAdded:
		return locales.ErrHeldAdded()
	case workbench.HistoryConflict:
		return withDetail(locales.ErrHeldConflict(), s.say(c.Err))
	}
	return withDetail(locales.ErrHeldUnreadable(), s.say(c.Err))
}

// heldBack is the message of a session that waits for a check, if one does.
func (s *Shell) heldBack(id string) heldMessage {
	for _, p := range s.wb.Outbox(id).Pending {
		if p.State == workbench.PendingFailed && heldCheck(p.Err) != nil {
			return heldMessage{pending: p.ID, text: p.Message.Text}
		}
	}
	q := s.wb.Queue(id)
	if q.Paused != workbench.PausedItem {
		return heldMessage{}
	}
	for _, m := range q.Items {
		if m.State == model.QueuedWaiting {
			if heldCheck(m.Err) == nil {
				break
			}
			return heldMessage{queued: m.ID, text: m.Text}
		}
	}
	return heldMessage{}
}

// canCheckHistory reports whether the session has a native one to be compared
// with. A snapshot has none.
func canCheckHistory(x model.Session) bool { return x.Import != nil && x.NativeID() != "" }

// openSync opens the dialog on a check, or looks for one when nil.
func (s *Shell) openSync(id string, c *workbench.HistoryCheck) {
	s.closeSync()
	s.syncing = &historySync{session: id, check: c}
	if c == nil {
		s.recheck(s.syncing, false)
	}
}

// closeSync closes the dialog, and cancels what it waits for. A message held
// back stays where it is.
func (s *Shell) closeSync() {
	if u := s.syncing; u != nil && u.cancel != nil {
		u.cancel()
	}
	s.syncing = nil
}

// runSync does what may wait for the Agent, then, on the main thread, then.
// One step at a time: a second click does nothing.
func (s *Shell) runSync(u *historySync, step syncStep, do func(context.Context) error, then func(error)) {
	if u.step != syncIdle {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.step, u.cancel = step, cancel
	go func() {
		defer cancel()
		err := do(ctx)
		s.later(func() {
			u.step, u.cancel = syncIdle, nil
			then(err)
		})
	}()
}

// recheck compares the two anew. changed says that it is because they no longer
// were as the user confirmed.
func (s *Shell) recheck(u *historySync, changed bool) {
	if u.step != syncIdle {
		return
	}
	u.check, u.err, u.sure, u.done, u.changed = nil, nil, false, nil, changed
	var c *workbench.HistoryCheck
	s.runSync(u, syncChecking, func(ctx context.Context) (err error) {
		c, err = s.wb.CheckHistory(ctx, u.session)
		return err
	}, func(err error) { u.check, u.err = c, err })
}

// syncFailed shows why a step failed. What changed since the check is shown as
// it is now, to be confirmed anew.
func (s *Shell) syncFailed(u *historySync, err error) {
	if errors.Is(err, workbench.ErrHistoryStale) || errors.Is(err, workbench.ErrHistoryUnlocated) {
		s.recheck(u, true)
		return
	}
	u.check, u.err = nil, err
}

// appendNative adds what is new, as shown, then sends the message that waited
// for it. Closing the dialog meanwhile keeps that from being sent.
func (s *Shell) appendNative(u *historySync, waiting heldMessage) {
	c := u.check
	var got workbench.HistoryAppended
	s.runSync(u, syncAppending, func(ctx context.Context) (err error) {
		got, err = s.wb.AppendHistory(ctx, c)
		return err
	}, func(err error) {
		switch {
		case s.syncing != u:
		case err != nil:
			s.syncFailed(u, err)
		case waiting.any():
			if n := len(got.Kept); n > 0 {
				s.notice = locales.SyncKept(n)
			}
			s.sendHeld(u, waiting)
		default:
			u.done = &got
		}
	})
}

// saveSnapshot keeps the native history as it is now as a session of its own.
func (s *Shell) saveSnapshot(u *historySync) {
	c := u.check
	var x model.Session
	s.runSync(u, syncSaving, func(ctx context.Context) (err error) {
		x, err = s.wb.SnapshotHistory(ctx, c)
		return err
	}, func(err error) {
		switch {
		case err == nil:
			// Also when closed meanwhile: it is not to be saved twice.
			if s.snapshots == nil {
				s.snapshots = map[snapshotKey]string{}
			}
			s.snapshots[keyOf(c)] = x.ID
		case s.syncing == u:
			s.syncFailed(u, err)
		}
	})
}

func keyOf(c *workbench.HistoryCheck) snapshotKey {
	return snapshotKey{c.SessionID, c.NativeID, c.Boundary}
}

// snapshotOf is the snapshot this window saved of what a check found, "" when
// there is none, or it was deleted.
func (s *Shell) snapshotOf(c *workbench.HistoryCheck) string {
	id := s.snapshots[keyOf(c)]
	if _, ok := s.wb.Session(id); !ok {
		return ""
	}
	return id
}

// continueNative goes on in the native session though its context may differ,
// which the user accepted, and sends the message that waited, if any.
func (s *Shell) continueNative(u *historySync, waiting heldMessage) {
	if u.step != syncIdle || !u.sure {
		return
	}
	if err := s.wb.ContinueHistory(u.check); err != nil {
		s.syncFailed(u, err)
		return
	}
	s.sendHeld(u, waiting)
}

// sendHeld closes the dialog and sends the message shown in it, once: not if it
// was sent, changed or taken back meanwhile, as in another window.
func (s *Shell) sendHeld(u *historySync, waiting heldMessage) {
	if u.step != syncIdle {
		return
	}
	s.closeSync()
	switch {
	case !waiting.any():
	case s.heldBack(u.session) != waiting:
		s.notice = locales.SyncNotSent()
	case waiting.queued != "":
		s.queueDone(s.wb.ResumeQueue(u.session))
	default:
		s.retryPending(u.session, waiting.pending)
	}
}

// syncMenu is the entry of the session's menu.
func (s *Shell) syncMenu(m *ui.Menu, x model.Session) {
	if canCheckHistory(x) && m.Item(locales.SyncMenu()).Disabled(s.wb.Status(x.ID).Running).Chosen() {
		s.openSync(x.ID, nil)
	}
}
