package workbench

import (
	"errors"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// The queue: messages the user sent while a turn ran, kept with the data
// until their turns come, one turn each. The workbench alone takes them,
// so that windows cannot send one twice.
//
// The first is claimed under w.mu, then sent as any message is (accept,
// deliver). It leaves the queue in the transaction that records it, before
// the Agent gets it: what a crash leaves in the queue was never sent.

// Errors of the queue, which the shell words for the user.
var (
	// ErrQueueWaiting: messages queued before this one go first.
	ErrQueueWaiting = errors.New("messages are queued already")
	// ErrQueueReset: the command, or a new native session (Recover), leaves
	// the context messages were queued for: they go first, or are cleared.
	ErrQueueReset = errors.New("the queue must be empty before the context is reset")
	// ErrCommandNotQueued: commands that run a turn are not queued.
	ErrCommandNotQueued = errors.New("a command cannot be queued")
	// ErrNoSuchQueued: the message was sent or removed.
	ErrNoSuchQueued = errors.New("no such queued message")
	// ErrQueueChanged: another window, or the queue going on, changed what
	// the operation was asked for.
	ErrQueueChanged = errors.New("the queue changed meanwhile")

	// errQueueHeld: the queue was paused after its first message was claimed.
	errQueueHeld = errors.New("the queue is paused")
)

// QueuePause is why a queue does not go on by itself, until ResumeQueue.
type QueuePause string

const (
	NotPaused QueuePause = ""
	// PausedByUser: with PauseQueue.
	PausedByUser QueuePause = "user"
	// PausedStopped: the user stopped a turn.
	PausedStopped QueuePause = "stopped"
	// PausedLimited, PausedRefused, PausedFailed and PausedUnknown: the turn
	// before did not complete (agent.EndReason). Unknown is also a message
	// of which it cannot be told whether the Agent has it.
	PausedLimited QueuePause = "limited"
	PausedRefused QueuePause = "refused"
	PausedFailed  QueuePause = "failed"
	PausedUnknown QueuePause = "unknown"
	// PausedItem: the first message cannot be sent (QueuedMessage.Err).
	PausedItem QueuePause = "item"
	// PausedRestart: aibo was started again.
	PausedRestart QueuePause = "restart"
	// PausedReset: the Agent's context is no longer the one the messages
	// were queued for.
	PausedReset QueuePause = "reset"
	// PausedAgent: the Agent was configured anew, or removed.
	PausedAgent QueuePause = "agent"
	// PausedRollback: going back was not done whole (RollBack).
	PausedRollback QueuePause = "rollback"
	// PausedGoal: the Agent did not pause its goal for the queue.
	PausedGoal QueuePause = "goal"
)

// Queue is a session's queue at one moment.
type Queue struct {
	Items  []QueuedMessage
	Paused QueuePause
	// Revision changes with the messages and their order (ClearQueue).
	Revision int
}

// QueuedMessage is a message of the queue.
type QueuedMessage struct {
	model.Queued
	// Sending is set on the first while it is on its way; it is then in the
	// outbox too, and can no longer be changed.
	Sending bool
	// Editing is set while a window edits it (EditingQueued).
	Editing bool
	// Appended is set when it was handed over to be appended, rather than to
	// steer (Workbench.Appends).
	Appended bool
	// Err is why it could not be sent.
	Err error
}

// queued is a message of the queue in memory. w.mu guards it.
type queued struct {
	model.Queued
	// claimed is set from when it is taken to be sent until it is recorded
	// or given back.
	claimed bool
	err     error
	// attempt is the ID it was last steered under (agent.Turn.ID), "" once it
	// certainly did not arrive, and target the turn it was to join: what the
	// Agent tells late still settles it.
	attempt, target string
	// appended is set when it was handed over with agent.Appender.
	appended bool
}

// taken reports whether it is on its way to the Agent, to begin a turn or to
// join one, and can no longer be changed. w.mu is held.
func (q *queued) taken() bool { return q.claimed || q.State == model.QueuedSteering }

// Queue returns a session's queue.
func (w *Workbench) Queue(id string) Queue {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	if s == nil {
		return Queue{}
	}
	out := Queue{Paused: s.paused, Revision: s.queueRev}
	for _, q := range s.queue {
		out.Items = append(out.Items, QueuedMessage{Queued: q.Clone(), Sending: q.claimed, Editing: w.edited(q.ID), Appended: q.appended, Err: q.err})
	}
	return out
}

// openQueues reads the queues a previous run left, which wait for the user.
func (w *Workbench) openQueues() error {
	if err := w.st.LoseSteering(); err != nil {
		return err
	}
	all, err := w.st.Queues()
	if err != nil {
		return err
	}
	for id, items := range all {
		s := w.sessions[id]
		if s == nil {
			continue
		}
		for _, q := range items {
			s.queue = append(s.queue, &queued{Queued: q})
		}
		s.paused = PausedRestart
	}
	return nil
}

// QueueMessage puts a message at the end of a session's queue, with the
// references drafted for the session, to be sent as a turn of its own once
// the turns before it completed: at once, when none runs. What SendMessage
// would refuse is refused, and so are commands that run a turn; the
// controls' own commands are carried out as SendMessage does. Images are
// refused when the Agent, as connected now, takes none
// (agent.ErrImagesUnsupported); while none is connected, that is found out
// before the message leaves the queue.
func (w *Workbench) QueueMessage(id string, o Outgoing) error {
	return w.addQueued(id, o, false)
}

// addQueued puts a message in the queue, to wait there, or with steer, to
// join the running turn (SteerMessage).
func (w *Workbench) addQueued(id string, o Outgoing, steer bool) error {
	support := w.InputSupport(id)
	o = o.clone()
	if _, err := w.turnImages(id, o.Attachments); err != nil {
		return err
	}
	if len(o.Attachments) > 0 {
		if err := w.connectedTakesImages(id); err != nil {
			return err
		}
	}
	w.mu.Lock()
	s, ok := w.sessions[id]
	switch {
	case !ok:
		w.mu.Unlock()
		return ErrNoSuchSession
	case w.closing:
		w.mu.Unlock()
		return errWorkbenchClosing
	case importedReadOnly(s.info):
		w.mu.Unlock()
		return ErrImportedReadOnly
	case s.resumeFailed != nil:
		w.mu.Unlock()
		return ErrNeedsRecovery
	case s.rolling:
		// Written for the context on its way out.
		w.mu.Unlock()
		return ErrRollingBack
	}
	name, arg := o.Command, strings.TrimSpace(o.Text)
	if name == "" {
		if word := slashCommand.FindStringSubmatch(o.Text); word != nil {
			if !w.isCommand(s, word[1]) {
				err := w.slashError(s, word[1])
				w.mu.Unlock()
				return err
			}
			name, arg = word[1], strings.TrimSpace(strings.TrimPrefix(o.Text, word[0]))
		}
	}
	if name != "" {
		c, err := w.invoked(s, name)
		w.mu.Unlock()
		if err != nil {
			return err
		}
		if c.Handling == agent.ByGoal {
			// Its own turn, if it takes one, waits for none (ErrTurnRunning).
			rest, err := w.acceptGoalCommand(id, arg)
			return finishLater(rest, err, nil)
		}
		if controlled(c) && c.Handling != agent.ByCompact {
			return w.control(id, c, arg)
		}
		return ErrCommandNotQueued
	}
	q := &queued{Queued: model.Queued{ID: newID("q_"), Version: 1, Text: o.Text, Mentions: o.Mentions, Attachments: o.Attachments, CreatedAt: w.now()}}
	for _, r := range w.drafts(id) {
		q.Refs = append(q.Refs, r.ID)
	}
	err := w.checkQueued(s, q.Queued)
	start := func() {}
	if err == nil && steer {
		if err = w.canSteer(s, support, o, q.Refs); err == nil {
			start, err = w.steer(id, s, q, appends(s.native, support), func(next model.Queued) error { return w.st.AddQueued(id, next) })
		}
	} else if err == nil {
		err = w.st.AddQueued(id, q.Queued)
	}
	if err != nil {
		w.mu.Unlock()
		return err
	}
	s.queue = append(s.queue, q)
	s.queueRev++
	if !s.busy() && s.paused == NotPaused {
		// The turn it was to follow ended just before, as s.halt says.
		s.paused = s.halt
	}
	n := len(s.queue)
	w.mu.Unlock()
	w.log.Info("message queued", "session", id, "queued", n, "steered", steer)
	w.notify(Change{SessionID: id})
	start()
	w.advance(id)
	return nil
}

// checkQueued says what is wrong with a message to queue. w.mu is held.
func (w *Workbench) checkQueued(s *session, q model.Queued) error {
	ws, _ := w.workspace(s.info.WorkspaceID)
	if _, ok := turnFiles(q.Mentions, ws.Path, s.info.ReadDirs); !ok {
		return ErrNotReadable
	}
	if strings.TrimSpace(q.Text) == "" && len(q.Mentions) == 0 && len(q.Attachments) == 0 && len(q.Refs) == 0 {
		return ErrEmptyMessage
	}
	return nil
}

// changeable returns a message of the queue to change, as a window saw it
// at version, and its place. w.mu is held.
func (w *Workbench) changeable(id, queuedID string, version int) (*session, int, error) {
	s := w.sessions[id]
	if s == nil {
		return nil, 0, ErrNoSuchSession
	}
	i := slices.IndexFunc(s.queue, func(q *queued) bool { return q.ID == queuedID })
	switch {
	case i < 0 || s.queue[i].taken():
		return nil, 0, ErrNoSuchQueued
	case s.queue[i].Version != version:
		return nil, 0, ErrQueueChanged
	}
	return s, i, nil
}

// EditQueued replaces the text, the mentions and the attachments of a
// queued message with o's, and keeps only those of its references in refs.
// version is the message's as the window has it (ErrQueueChanged).
func (w *Workbench) EditQueued(id, queuedID string, version int, o Outgoing, refs []string) error {
	o = o.clone()
	if _, err := w.turnImages(id, o.Attachments); err != nil {
		return err
	}
	w.mu.Lock()
	s, i, err := w.changeable(id, queuedID, version)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	if word := slashCommand.FindStringSubmatch(o.Text); o.Command != "" || word != nil {
		err := ErrCommandNotQueued
		if word != nil && !w.isCommand(s, word[1]) {
			err = w.slashError(s, word[1])
		}
		w.mu.Unlock()
		return err
	}
	q := s.queue[i]
	next := model.Queued{ID: q.ID, State: q.State, Version: q.Version + 1, Text: o.Text, Mentions: o.Mentions, Attachments: o.Attachments, CreatedAt: q.CreatedAt}
	var dropped []string
	for _, r := range q.Refs {
		if slices.Contains(refs, r) {
			next.Refs = append(next.Refs, r)
		} else {
			dropped = append(dropped, r)
		}
	}
	if err = w.checkQueued(s, next); err == nil {
		err = w.st.UpdateQueued(next, dropped)
	}
	if err != nil {
		w.mu.Unlock()
		return err
	}
	attachments := q.Attachments
	// What the Agent may have is no longer this message.
	q.Queued, q.err, q.attempt = next, nil, ""
	s.queueRev++
	for _, r := range dropped {
		delete(w.refs, r)
	}
	w.mu.Unlock()
	w.discard(attachments)
	w.notify(Change{SessionID: id})
	return nil
}

// MoveQueued moves a queued message one place up, or down. At the end, or
// behind one on its way, it stays.
func (w *Workbench) MoveQueued(id, queuedID string, version int, up bool) error {
	w.mu.Lock()
	s, i, err := w.changeable(id, queuedID, version)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	j := i + 1
	if up {
		j = i - 1
	}
	if j < 0 || j >= len(s.queue) || s.queue[j].claimed {
		w.mu.Unlock()
		return nil
	}
	a, b := s.queue[i].Queued, s.queue[j].Queued
	a.Version++
	b.Version++
	if err := w.st.SwapQueued(a, b); err != nil {
		w.mu.Unlock()
		return err
	}
	s.queue[i].Version, s.queue[j].Version = a.Version, b.Version
	s.queue[i], s.queue[j] = s.queue[j], s.queue[i]
	s.queueRev++
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	// The first may have waited for being edited, which this one is not.
	w.advance(id)
	return nil
}

// RemoveQueued takes a message out of the queue, with all it carries.
func (w *Workbench) RemoveQueued(id, queuedID string, version int) error {
	w.mu.Lock()
	s, i, err := w.changeable(id, queuedID, version)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	return w.removeQueued(id, s, []*queued{s.queue[i]})
}

// ClearQueue takes every message out of the queue but one on its way.
// revision is the queue's as the user confirmed it (ErrQueueChanged).
func (w *Workbench) ClearQueue(id string, revision int) error {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if s.queueRev != revision {
		w.mu.Unlock()
		return ErrQueueChanged
	}
	var gone []*queued
	for _, q := range s.queue {
		if !q.taken() {
			gone = append(gone, q)
		}
	}
	return w.removeQueued(id, s, gone)
}

// removeQueued removes messages of the queue. w.mu is held, and released.
func (w *Workbench) removeQueued(id string, s *session, gone []*queued) error {
	var rows []model.Queued
	var attachments []model.Attachment
	for _, q := range gone {
		rows, attachments = append(rows, q.Queued), append(attachments, q.Attachments...)
	}
	if err := w.st.RemoveQueued(rows...); err != nil {
		w.mu.Unlock()
		return err
	}
	for _, q := range gone {
		s.unqueue(q)
		for _, r := range q.Refs {
			delete(w.refs, r)
		}
	}
	w.mu.Unlock()
	w.discard(attachments)
	w.notify(Change{SessionID: id})
	// The one after it may have waited for it, as while it was edited.
	w.advance(id)
	return nil
}

// discard removes the attachments no message carries any more.
func (w *Workbench) discard(as []model.Attachment) {
	for _, a := range as {
		if err := w.DiscardAttachment(a); err != nil {
			w.log.Warn("removing an attachment", "error", err.Error())
		}
	}
}

// unqueue takes q out of the queue. An empty queue has nothing to pause.
// w.mu is held.
func (s *session) unqueue(q *queued) {
	s.queue = slices.DeleteFunc(s.queue, func(x *queued) bool { return x == q })
	s.queueRev++
	if len(s.queue) == 0 {
		s.paused = NotPaused
	}
}

// PauseQueue keeps the queue from going on once the running turn ends. An
// empty queue is not paused.
func (w *Workbench) PauseQueue(id string) error {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if s.paused == NotPaused {
		s.pause(PausedByUser)
	}
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return nil
}

// ResumeQueue lets the queue go on, from its first message: at once, when
// no turn runs. It never sends again a message that left the queue (Retry).
func (w *Workbench) ResumeQueue(id string) error {
	w.mu.Lock()
	s := w.sessions[id]
	switch {
	case s == nil:
		w.mu.Unlock()
		return ErrNoSuchSession
	case s.resumeFailed != nil:
		w.mu.Unlock()
		return ErrNeedsRecovery
	}
	s.paused, s.halt = NotPaused, NotPaused
	for _, q := range s.queue {
		if q.State == model.QueuedWaiting {
			q.err = nil
		}
	}
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	w.advance(id)
	return nil
}

// pause pauses the queue for why, unless it is empty. w.mu is held.
func (s *session) pause(why QueuePause) {
	if len(s.queue) > 0 {
		s.paused = why
	}
}

// halted notes that the last turn did not complete, and pauses the queue.
// w.mu is held.
func (s *session) halted(why QueuePause) {
	s.halt = why
	s.pause(why)
}

// turnOver notes how the running turn ended: the queue goes on only after
// one that completed, which the user did not stop. w.mu is held.
func (s *session) turnOver(reason agent.EndReason) {
	switch {
	case s.stopped || reason == agent.EndCanceled:
		s.halted(PausedStopped)
	case reason == agent.EndLimited:
		s.halted(PausedLimited)
	case reason == agent.EndRefused:
		s.halted(PausedRefused)
	case reason == agent.EndFailed:
		s.halted(PausedFailed)
	case reason != agent.EndCompleted:
		s.halted(PausedUnknown)
	}
}

// editedQueued is a queued message a window edits.
type editedQueued struct{ session, id string }

// EditingQueued says which queued message a window is editing, "" for
// none: the queue does not send it meanwhile, but waits.
func (w *Workbench) EditingQueued(window, sessionID, queuedID string) {
	w.mu.Lock()
	old, was := w.editing[window]
	if queuedID == "" {
		delete(w.editing, window)
	} else {
		if w.editing == nil {
			w.editing = map[string]editedQueued{}
		}
		w.editing[window] = editedQueued{sessionID, queuedID}
	}
	w.mu.Unlock()
	if was {
		w.notify(Change{SessionID: old.session})
		w.advance(old.session)
	}
	if queuedID != "" {
		w.notify(Change{SessionID: sessionID})
	}
}

// edited reports whether a window edits a queued message. w.mu is held.
func (w *Workbench) edited(queuedID string) bool {
	for _, e := range w.editing {
		if e.id == queuedID {
			return true
		}
	}
	return false
}

// claim takes the first message of the queue to send it, or returns nil
// when it is not its turn: a turn runs or is still being handed over, one is
// being steered, the queue is paused, or the message is taken already or
// being edited. Those that did not join a turn are passed over: they wait
// for the user.
func (w *Workbench) claim(id string) (*queued, Outgoing) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	if s == nil || w.closing || s.busy() || s.handing || s.modelChanging || s.paused != NotPaused || s.resumeFailed != nil {
		return nil, Outgoing{}
	}
	i := slices.IndexFunc(s.queue, func(q *queued) bool { return q.State == model.QueuedWaiting })
	if i < 0 {
		return nil, Outgoing{}
	}
	q := s.queue[i]
	if q.claimed || w.edited(q.ID) {
		return nil, Outgoing{}
	}
	q.claimed = true
	return q, Outgoing{Text: q.Text, Mentions: q.Mentions, Attachments: q.Attachments}.clone()
}

// advance sends the first message of the queue if it is its turn. It is
// called whenever that may have come about, without w.mu, and does not
// wait for the Agent. The goal makes way for the queue, and goes on after it.
func (w *Workbench) advance(id string) {
	w.steerGoal(id)
	for {
		q, o := w.claim(id)
		if q == nil {
			return
		}
		rest, err := w.accept(id, o, "", q)
		if err == nil {
			w.notify(Change{SessionID: id})
			inBackground(rest, nil)
			return
		}
		// Another turn began first, or the queue was paused: nothing is wrong
		// with the message, and claim says when its time comes again.
		later := errors.Is(err, ErrTurnRunning) || errors.Is(err, errQueueHeld)
		w.mu.Lock()
		q.claimed = false
		if s := w.sessions[id]; s != nil && !later {
			q.err = err
			s.pause(PausedItem)
		}
		w.mu.Unlock()
		if !later {
			w.log.Warn("queued message not sent", "session", id, "error", err.Error())
			w.notify(Change{SessionID: id})
			return
		}
	}
}

// giveBack returns a message on its way, which was not recorded, from the
// outbox to its place at the head of the queue. w.mu is held.
func (s *session) giveBack(p *pendingSend) {
	p.queued.claimed, p.queued.err = false, p.err
	s.drop(p)
}
