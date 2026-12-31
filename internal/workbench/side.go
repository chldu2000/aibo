package workbench

import (
	"context"
	"errors"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Side conversations: questions about a session, asked beside it. Each is a
// session of its own, of any Agent that can be kept read-only, given a
// reference to the messages up to then. The session asked about gets
// nothing of it, neither messages nor approvals, unless the user references
// the answer back. It is temporary until saved.

// Errors of side conversations, which the shell words for the user.
var (
	// ErrCannotSide: the Agent cannot be kept from changing files.
	ErrCannotSide = errors.New("the Agent cannot be held to reading only")
	// ErrReadOnlySession: a side conversation has no modes and no commands.
	ErrReadOnlySession = errors.New("the side conversation is read-only")
)

// SideAgents lists the Agents a side conversation can be had with.
func (w *Workbench) SideAgents() []AgentInfo {
	return slices.DeleteFunc(w.Agents(), func(a AgentInfo) bool { return !agent.CanEnforceReadOnly(w.agent(a.Kind)) })
}

// AskSide opens a side conversation about the source session's messages
// from..to (0, 0 for all that ended) with an Agent, which need not be the
// source's. Its first message delivers the reference to them.
func (w *Workbench) AskSide(sourceID string, from, to int, kind agent.Kind) (model.Session, error) {
	w.mu.Lock()
	src, ok := w.sessions[sourceID]
	a := w.agent(kind)
	var err error
	switch {
	case !ok:
		err = ErrNoSuchSession
	case w.closing:
		err = errWorkbenchClosing
	case a == nil:
		err = ErrUnknownAgent
	case !agent.CanEnforceReadOnly(a) || src.info.Temporary:
		err = ErrCannotSide
	}
	var ms []model.Message
	if err == nil {
		ms, err = w.rangeOf(sourceID, src, from, to)
	}
	if err != nil {
		w.mu.Unlock()
		return model.Session{}, err
	}
	now := w.now()
	x := model.Session{ID: newID("s_"), WorkspaceID: src.info.WorkspaceID, Agent: kind, CreatedAt: now, ActiveAt: now, Temporary: true, ReadOnly: true,
		Origin: &model.Origin{Kind: model.Side, SessionID: sourceID, Title: src.info.Title, Agent: src.info.Agent, Seq: ms[len(ms)-1].Seq}}
	if kind == src.info.Agent {
		x.Model, x.Effort = src.info.Model, src.info.Effort
	}
	ws, _ := w.workspace(x.WorkspaceID)
	r := w.newReference(newID("ref_"), src.info, ws, Target{SessionID: x.ID, Agent: kind, WorkspaceID: ws.ID}, ws, ms)
	r.TargetID = x.ID
	if err = w.st.CreateSession(x); err == nil {
		if err = w.st.AddReference(r); err != nil {
			w.st.DeleteSession(x.ID)
		}
	}
	if err != nil {
		w.mu.Unlock()
		return model.Session{}, err
	}
	w.sessions[x.ID] = &session{info: x, loaded: true}
	w.refs[r.ID] = &r
	w.mu.Unlock()
	w.log.Info("side conversation opened", "session", sourceID, "side", x.ID, "agent", string(kind), "messages", len(ms))
	w.notify(Change{SessionID: x.ID})
	return x, nil
}

// Sides returns a session's side conversations not saved, oldest first.
func (w *Workbench) Sides(sourceID string) []model.Session {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sides(sourceID)
}

func (w *Workbench) sides(sourceID string) []model.Session {
	var out []model.Session
	for _, s := range w.sessions {
		if s.info.Temporary && s.info.Origin != nil && s.info.Origin.SessionID == sourceID {
			out = append(out, s.info)
		}
	}
	slices.SortFunc(out, func(a, b model.Session) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return out
}

// SaveSide makes a side conversation a session like any other: listed, kept,
// and in its Agent's ordinary mode, no longer read-only. A turn still
// running ends as it began.
func (w *Workbench) SaveSide(id string) error { return w.keepSide(id, false) }

func (w *Workbench) keepSide(id string, archived bool) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok || !s.info.Temporary {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	mode := w.settings.DefaultModes[s.info.Agent]
	err := w.st.SetApproval(id, mode, nil)
	if err == nil {
		err = w.st.SaveSide(id, archived)
	}
	if err != nil {
		w.mu.Unlock()
		return err
	}
	s.info.Temporary, s.info.ReadOnly, s.info.Archived, s.info.Mode = false, false, archived, mode
	var stop agent.Session
	if s.busy() {
		s.restart = true
	} else if s.native != nil {
		// What it could not do was settled as it started.
		stop = w.detach(id, s)
	}
	w.mu.Unlock()
	if stop != nil {
		stop.Close()
	}
	w.notify(Change{SessionID: id})
	return nil
}

// DiscardSide closes a side conversation and deletes it. One another session
// has a reference to is archived instead: the reference still reads it.
func (w *Workbench) DiscardSide(id string) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok || !s.info.Temporary {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	kept := w.referenced(id)
	w.mu.Unlock()
	if !kept {
		return w.DeleteSession(id)
	}
	if err := w.Stop(id); err != nil {
		w.log.Warn("stopping a side conversation", "session", id, "error", err.Error())
	}
	return w.keepSide(id, true)
}

// referenced reports whether another session has a reference to one. w.mu
// is held, or nothing else runs yet.
func (w *Workbench) referenced(id string) bool {
	for _, r := range w.refs {
		if r.SourceID == id && r.TargetID != id {
			return true
		}
	}
	return false
}

// dropSides removes the side conversations a previous run left, as
// DiscardSide would have.
func (w *Workbench) dropSides() error {
	for id, s := range w.sessions {
		if !s.info.Temporary {
			continue
		}
		if w.referenced(id) {
			if err := w.st.SaveSide(id, true); err != nil {
				return err
			}
			s.info.Temporary, s.info.ReadOnly, s.info.Archived = false, false, true
			continue
		}
		if err := w.st.DeleteSession(id); err != nil {
			return err
		}
		delete(w.sessions, id)
		for rid, r := range w.refs {
			if r.TargetID == id {
				delete(w.refs, rid)
			}
		}
	}
	return nil
}

// refuseRequest turns down what a read-only session's Agent asks for. The
// adapter keeps it from asking; if it does, nobody is there to answer.
func (w *Workbench) refuseRequest(id string, native agent.Session, e agent.ApprovalRequested) {
	w.log.Warn("request of a read-only session refused", "session", id, "action", string(e.Action))
	i := slices.IndexFunc(e.Options, func(o agent.ApprovalOption) bool { return o.Kind.Denies() })
	var err error
	if i >= 0 {
		err = native.RespondApproval(context.Background(), e.ID, e.Options[i].ID, "")
	} else {
		err = native.Interrupt(context.Background())
	}
	if err != nil {
		w.log.Warn("refusing a request", "session", id, "error", err.Error())
	}
}

// startable is why a's session cannot start as info asks, or nil: an Agent
// configured anew may no longer do what the session needs.
func startable(info model.Session, a agent.Agent) error {
	if importedReadOnly(info) {
		return ErrImportedReadOnly
	}
	if info.ReadOnly && !agent.CanEnforceReadOnly(a) {
		return ErrCannotSide
	}
	if info.ForkPoint() != nil && !agent.CanFork(a) {
		return errors.Join(agent.ErrResumeFailed, ErrCannotFork)
	}
	return nil
}
