package workbench

import (
	"context"
	"errors"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// The outbox: the messages accepted to be sent and not recorded yet, as
// while the Agent starts, and those that did not go, until the user sends
// them again or takes them back. It is kept in memory only.

// Errors of the outbox, which the shell words for the user.
var (
	// ErrSendCanceled: the user stopped the message before it was recorded.
	ErrSendCanceled = errors.New("the message was canceled before it was sent")
	// ErrNoSuchPending: the message was sent, or taken back.
	ErrNoSuchPending = errors.New("no such unsent message")
	// ErrDraftInUse: the composer holds references of another message.
	ErrDraftInUse = errors.New("the composer has a draft already")
)

// DeliveryError is why a message accepted to be sent did not go. It
// unwraps to the cause.
type DeliveryError struct {
	// ID is the message's in the outbox (PendingMessage.ID).
	ID string
	// Seq is the message's once it was recorded: the Agent may have got
	// it, and it is not in the outbox. 0 when nothing was recorded.
	Seq int
	Err error
}

func (e *DeliveryError) Error() string { return e.Err.Error() }
func (e *DeliveryError) Unwrap() error { return e.Err }

// PendingState is where a message of the outbox is.
type PendingState int

const (
	// PendingSending: on its way, waiting for the Agent to start or resume.
	PendingSending PendingState = iota
	// PendingFailed: not sent, for PendingMessage.Err.
	PendingFailed
	// PendingCanceled: the user stopped it.
	PendingCanceled
)

// PendingMessage is a message of the outbox.
type PendingMessage struct {
	// ID stays the message's through its retries.
	ID string
	// Message is the message as it will be recorded, with no Seq yet.
	Message model.Message
	State   PendingState
	Err     error
}

// Recorded is the last message of a session that left the outbox for its
// history: its ID there, and its Seq now.
type Recorded struct {
	ID  string
	Seq int
}

// Outbox is a session's outbox at one moment: a message is either in
// Pending, or recorded, up to Last.
type Outbox struct {
	Pending []PendingMessage
	Last    Recorded
}

// pendingSend is a message in the outbox. w.mu guards it.
type pendingSend struct {
	id string
	// attempt is the turn sending it (session.turn), "" while none does:
	// whoever clears it first, by recording, canceling or failing the
	// message, settles the attempt.
	attempt string
	// queued is the message of the queue it is, where it goes back to when it
	// is not recorded; nil for one sent at once.
	queued *queued
	// o is what the user composed; m what it comes to; refs the
	// references it carries, which the composer no longer shows.
	o    Outgoing
	m    model.Message
	refs []model.Reference

	state PendingState
	err   error
}

// clone copies o, so that the copy shares nothing with the composer.
func (o Outgoing) clone() Outgoing {
	o.Mentions, o.Attachments = slices.Clone(o.Mentions), slices.Clone(o.Attachments)
	return o
}

// pending returns the session's outbox message id, or nil. w.mu is held.
func (s *session) pending(id string) *pendingSend {
	for _, p := range s.outbox {
		if p.id == id {
			return p
		}
	}
	return nil
}

// sending returns the message the running turn is about to record, or nil.
// w.mu is held.
func (s *session) sending() *pendingSend {
	for _, p := range s.outbox {
		if p.attempt != "" {
			return p
		}
	}
	return nil
}

// holds reports whether a message of the outbox or the queue carries a
// reference, which is then not in the composer. w.mu is held.
func (s *session) holds(refID string) bool {
	return slices.ContainsFunc(s.outbox, func(p *pendingSend) bool {
		return slices.Contains(p.m.Refs, refID)
	}) || slices.ContainsFunc(s.queue, func(q *queued) bool {
		return slices.Contains(q.Refs, refID)
	})
}

// Outbox returns a session's outbox, in the order the messages were first
// sent.
func (w *Workbench) Outbox(id string) Outbox {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok {
		return Outbox{}
	}
	out := Outbox{Last: s.recorded}
	for _, p := range s.outbox {
		out.Pending = append(out.Pending, PendingMessage{ID: p.id, Message: p.m.Clone(), State: p.state, Err: p.err})
	}
	return out
}

// RetryPendingAsync sends a message of the outbox again as it was
// composed, leaving the composer alone. It checks the message anew: what
// is wrong with it now is returned, and becomes why it was not sent.
// Otherwise it is as SendMessageAsync.
func (w *Workbench) RetryPendingAsync(id, pendingID string, done func(error)) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	p := s.pending(pendingID)
	if p == nil {
		w.mu.Unlock()
		return ErrNoSuchPending
	}
	if s.running {
		w.mu.Unlock()
		return ErrTurnRunning
	}
	o := p.o.clone()
	if p.m.Command != nil {
		// As it was understood: the commands may not be known now.
		o.Command, o.Text = p.m.Command.Name, p.m.Text
	}
	w.mu.Unlock()

	rest, err := w.accept(id, o, pendingID, nil)
	if err != nil {
		w.mu.Lock()
		if s.pending(pendingID) == p && p.attempt == "" && !errors.Is(err, ErrTurnRunning) {
			p.state, p.err = PendingFailed, err
		}
		w.mu.Unlock()
		w.notify(Change{SessionID: id})
		return err
	}
	w.notify(Change{SessionID: id})
	inBackground(rest, done)
	return nil
}

// TakeBack removes a message from the outbox for the user to edit, and
// returns it as it was composed; its references are the composer's again,
// which must have none (ErrDraftInUse).
func (w *Workbench) TakeBack(id, pendingID string) (Outgoing, error) {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return Outgoing{}, ErrNoSuchSession
	}
	p := s.pending(pendingID)
	switch {
	case p == nil:
		w.mu.Unlock()
		return Outgoing{}, ErrNoSuchPending
	case p.attempt != "":
		w.mu.Unlock()
		return Outgoing{}, ErrTurnRunning
	case len(w.drafts(id)) > 0:
		w.mu.Unlock()
		return Outgoing{}, ErrDraftInUse
	}
	s.drop(p)
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return p.o.clone(), nil
}

// drop takes p out of the outbox. w.mu is held.
func (s *session) drop(p *pendingSend) {
	s.outbox = slices.DeleteFunc(s.outbox, func(q *pendingSend) bool { return q == p })
}

// enqueue puts a message about to be sent in the outbox as attempt, or,
// for a retry, back on its way in its place. w.mu is held.
func (s *session) enqueue(p *pendingSend, attempt string, m model.Message) *pendingSend {
	if p.id == "" {
		p.id = newID("p_")
	}
	if !slices.Contains(s.outbox, p) {
		s.outbox = append(s.outbox, p)
	}
	p.attempt, p.m, p.state, p.err = attempt, m, PendingSending, nil
	return p
}

// commit records an accepted message with its references, all or nothing,
// and takes it out of the outbox, unless its attempt was settled before.
// A failure to record leaves the attempt to be failed.
func (w *Workbench) commit(t *outgoingTurn) (model.Message, error) {
	now := w.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.settled(t); err != nil {
		return model.Message{}, err
	}
	s, m := t.s, t.pending.m.Clone()
	m.CreatedAt, m.FinishedAt = now, now
	m.TurnID, m.Delivery = t.turn, model.Submitting
	record := &model.Turn{ID: t.turn, StartedAt: s.since}
	q, queuedID := t.pending.queued, ""
	if q != nil {
		queuedID = q.ID
	}
	seq, err := w.st.BeginQueuedTurn(t.id, *record, m, queuedID)
	if err != nil {
		return model.Message{}, err
	}
	s.record, s.sentSeq = record, seq
	m.Seq = seq
	for _, rid := range m.Refs {
		if r := w.refs[rid]; r != nil {
			r.State, r.MessageSeq = model.Delivered, seq
		}
	}
	if t.cmd != nil {
		s.commandSeq = seq
	}
	t.pending.attempt = ""
	s.drop(t.pending)
	if q != nil {
		s.unqueue(q)
	}
	s.recorded = Recorded{ID: t.pending.id, Seq: seq}
	s.connecting, s.handing = NotConnecting, true
	s.msgs = append(s.msgs, m)
	w.measure(s, len(s.msgs)-1)
	if title := commandText(t.cmd, m.Text); s.info.Title == "" && !s.info.TitleManual && title != "" {
		s.info.Title = defaultTitle(title)
		w.st.SetTitle(t.id, s.info.Title, false)
	}
	s.info.ActiveAt, s.lastActive = now, now
	w.st.Touch(t.id, now)
	return m.Clone(), nil
}

// settled says why an accepted message may no longer be recorded, nil
// when it may. w.mu is held.
func (w *Workbench) settled(t *outgoingTurn) error {
	switch {
	case w.sessions[t.id] != t.s:
		return ErrNoSuchSession
	case t.pending.attempt != t.turn:
		return ErrSendCanceled
	case w.closing:
		return errWorkbenchClosing
	}
	return nil
}

// handed notes that the Agent took what turn sends. A stop that came while
// it was being handed over, before the Agent had a turn to interrupt, is
// passed on; the queue goes on if the turn ended already.
func (w *Workbench) handed(id, turn string, native agent.Session) {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || s.turn != turn {
		w.mu.Unlock()
		return
	}
	stop := s.stopAsked && s.running && s.native == native
	s.handing, s.stopAsked = false, false
	w.mu.Unlock()
	if stop {
		if err := native.Interrupt(context.Background()); err != nil {
			w.log.Warn("stopping a turn just sent", "session", id, "error", err.Error())
		}
	}
	w.advance(id)
}
