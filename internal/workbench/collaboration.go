package workbench

import (
	"context"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
)

// CollaborationModes returns the Agent's independent presets, if offered.
func (w *Workbench) CollaborationModes(ctx context.Context, kind agent.Kind) ([]agent.CollaborationMode, error) {
	if l, ok := w.agent(kind).(agent.CollaborationModeLister); ok {
		return l.CollaborationModes(ctx)
	}
	return nil, nil
}

// SetCollaborationMode selects a preset for the next turn.
func (w *Workbench) SetCollaborationMode(sessionID, mode string) error {
	w.mu.Lock()
	s := w.sessions[sessionID]
	if s == nil {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if s.running {
		w.mu.Unlock()
		return ErrTurnRunning
	}
	kind := s.info.Agent
	w.mu.Unlock()

	modes, err := w.CollaborationModes(context.Background(), kind)
	if err != nil {
		return err
	}
	if mode == "" || !slices.ContainsFunc(modes, func(m agent.CollaborationMode) bool { return m.ID == mode }) {
		return ErrNoSuchCollaborationMode
	}
	w.mu.Lock()
	err = w.setCollaborationMode(sessionID, s, mode)
	w.mu.Unlock()
	if err == nil {
		w.notify(Change{SessionID: sessionID})
	}
	return err
}

// setCollaborationMode commits a choice after the catalog lookup. w.mu is held.
func (w *Workbench) setCollaborationMode(id string, s *session, mode string) error {
	switch {
	case w.closing:
		return errWorkbenchClosing
	case w.sessions[id] != s:
		return ErrNoSuchSession
	case s.running:
		return ErrTurnRunning
	}
	return w.saveCollaborationMode(id, s, mode)
}

// saveCollaborationMode records a selected or reported mode. w.mu is held.
func (w *Workbench) saveCollaborationMode(id string, s *session, mode string) error {
	if s.info.CollaborationMode == mode {
		return nil
	}
	if err := w.st.SetCollaborationMode(id, mode); err != nil {
		return err
	}
	s.info.CollaborationMode = mode
	return nil
}

// collaborationModeReported follows native changes. A resume can report a
// mode from before the user last changed the session's selection.
func (w *Workbench) collaborationModeReported(id string, s *session, e agent.CollaborationModeReported) {
	s.reportedCollaborationMode = e.ID
	if e.ID != "" && (!e.Resumed || s.info.CollaborationMode == "") {
		if err := w.saveCollaborationMode(id, s, e.ID); err != nil {
			w.log.Warn("could not save reported collaboration mode", "session", id, "error", err)
		}
	}
}
