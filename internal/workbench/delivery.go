package workbench

import (
	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// The turns' records: which turn a message belongs to, how far the user's
// message got on its way to the Agent, and why a turn ended.

// Turns returns a session's turns in the order they began, the last still
// running or ended. Turns from before they were kept are not among them.
func (w *Workbench) Turns(id string) ([]model.Turn, error) {
	w.mu.Lock()
	_, ok := w.sessions[id]
	w.mu.Unlock()
	if !ok {
		return nil, ErrNoSuchSession
	}
	return w.st.Turns(id)
}

// TurnEnds returns where a session's turns ended, how long each took and
// whether it was stopped, in order. Turns from before these were kept
// have none.
func (w *Workbench) TurnEnds(id string) []model.Marker {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok || w.load(id, s) != nil {
		return nil
	}
	return append([]model.Marker(nil), s.turns...)
}

// InputSupport is what the session's Agent, as connected now, declares it
// can do with each kind of input. It is nil, nothing being supported,
// while none is connected or when it declares nothing.
func (w *Workbench) InputSupport(id string) map[agent.InputKind]agent.InputSupport {
	w.mu.Lock()
	var native agent.Session
	if s := w.sessions[id]; s != nil {
		native = s.native
	}
	w.mu.Unlock()
	if d, ok := native.(agent.InputDeclarer); ok {
		return d.InputSupport()
	}
	return nil
}

// takesImages returns agent.ErrImagesUnsupported when native is known to
// take no images, and nil otherwise, as for none connected. It asks native:
// w.mu must not be held.
func takesImages(native agent.Session) error {
	if n, ok := native.(agent.ImageSupport); ok && !n.SupportsImages() {
		return agent.ErrImagesUnsupported
	}
	return nil
}

// connectedTakesImages is takesImages of the session's native session.
func (w *Workbench) connectedTakesImages(id string) error {
	w.mu.Lock()
	var native agent.Session
	if s := w.sessions[id]; s != nil {
		native = s.native
	}
	w.mu.Unlock()
	return takesImages(native)
}

// turnID is the running turn's record, which its messages name; "" when
// none runs. w.mu is held.
func (s *session) turnID() string {
	if s.record == nil {
		return ""
	}
	return s.record.ID
}

// delivery moves the user message seq to state, unless what is known of it
// already is more certain, and returns it, changed, or nil. w.mu is held.
func (w *Workbench) delivery(id string, s *session, seq int, state model.DeliveryState, by agent.Evidence) *model.Message {
	if seq == 0 || w.load(id, s) != nil {
		return nil
	}
	for i := len(s.msgs) - 1; i >= 0; i-- {
		m := &s.msgs[i]
		if m.Seq != seq {
			continue
		}
		if state != model.Submitting && !m.Delivery.Follows(state) {
			return nil
		}
		m.Delivery, m.DeliveryBy = state, by
		w.checkMessageWrite(id, s, seq, w.st.SetDelivery(id, *m))
		c := m.Clone()
		return &c
	}
	return nil
}

// handover notes how far the message of turn, seq, got, unless another turn
// began since, and tells the listeners.
func (w *Workbench) handover(id, turn string, seq int, state model.DeliveryState) {
	w.mu.Lock()
	var m *model.Message
	if s := w.sessions[id]; s != nil && s.turn == turn {
		m = w.delivery(id, s, seq, state, "")
	}
	w.mu.Unlock()
	if m != nil {
		w.notify(Change{SessionID: id, Message: m})
	}
}

// resubmitting notes that turn hands the message seq over again, whatever
// became of it before.
func (w *Workbench) resubmitting(id, turn string, seq int) {
	w.mu.Lock()
	if s := w.sessions[id]; s != nil && s.turn == turn {
		s.sentSeq = seq
	}
	w.mu.Unlock()
	w.handover(id, turn, seq, model.Submitting)
}

// confirmed records the Agent's confirmation of the last turn's message.
// w.mu is held. It returns the message, changed, or nil.
func (w *Workbench) confirmed(id string, s *session, e agent.Delivered) *model.Message {
	if e.TurnID == "" || e.TurnID != s.turn {
		w.log.Debug("confirmation of another turn", "session", id)
		return nil
	}
	if e.NativeID != "" && s.record != nil {
		s.record.NativeID = e.NativeID
		if err := w.st.SetTurnNativeID(s.record.ID, e.NativeID); err != nil {
			w.log.Warn("saving a turn's native ID", "session", id, "error", err)
		}
	}
	w.checkpointed(id, s, e.Checkpoint)
	return w.delivery(id, s, s.sentSeq, model.Accepted, e.By)
}

// checkpointed records the checkpoint of the files the running turn began
// with, if its Agent named one. w.mu is held.
func (w *Workbench) checkpointed(id string, s *session, checkpoint string) {
	if checkpoint == "" || s.record == nil || s.info.NativeID() == "" {
		return
	}
	if err := w.st.SetCheckpoint(s.record.ID, s.info.NativeID(), checkpoint); err != nil {
		w.log.Warn("saving a turn's checkpoint", "session", id, "error", err)
	}
}

// endRecord records how the running turn ended, and what that tells of
// its message, which it returns if changed. Without a turn recorded, as
// once it ended, it does nothing. w.mu is held.
func (w *Workbench) endRecord(id string, s *session, end agent.TurnEnded) *model.Message {
	if s.record == nil {
		return nil
	}
	t := *s.record
	s.record = nil
	t.EndedAt, t.Reason, t.Native = w.now(), end.Reason, end.Native
	if t.Boundary = end.Boundary; t.Boundary != "" {
		t.NativeSession = s.info.NativeID()
	}
	if err := w.st.EndTurn(t); err != nil {
		s.err = &Failure{StepSave, err}
	}
	state := model.Submitted
	if end.Reason == agent.EndUnknown {
		// The Agent may be gone without having read it.
		state = model.DeliveryUnknown
	}
	return w.delivery(id, s, s.sentSeq, state, "")
}

// failedDelivery is what an error of handing input to the Agent tells of
// the input, and of the turn it was to begin.
func failedDelivery(err error) (model.DeliveryState, agent.EndReason) {
	if agent.IsUndelivered(err) {
		return model.DeliveryFailed, agent.EndFailed
	}
	return model.DeliveryUnknown, agent.EndUnknown
}
