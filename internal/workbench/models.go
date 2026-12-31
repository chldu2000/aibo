package workbench

import (
	"context"
	"errors"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// ErrModelChanging: the Agent is asked to take another model just now.
var ErrModelChanging = errors.New("the model is being changed already")

// modelTimeout is how long an Agent may take over a model.
const modelTimeout = 15 * time.Second

// SetModel changes a session's model and reasoning effort, empty for the
// Agent's own: from its next turn on, or, while a turn runs, as
// Status.ModelTiming says (ErrTurnRunning when it cannot be then). A running
// native session is asked first, and then reports what it uses
// (Status.Model, Status.Effort): when it does not take them, the session
// keeps those it had. Else the session starts on them. What is queued runs
// on what the session has as its turn begins.
func (w *Workbench) SetModel(sessionID, model, effort string) error {
	w.mu.Lock()
	s, ok := w.sessions[sessionID]
	switch {
	case !ok:
		w.mu.Unlock()
		return ErrNoSuchSession
	case s.modelChanging:
		w.mu.Unlock()
		return ErrModelChanging
	case s.busy() && (s.rolling || s.native == nil || s.goal.timing == agent.ModelBetweenTurns):
		w.mu.Unlock()
		return ErrTurnRunning
	}
	native := s.native
	if native == nil {
		err := w.saveModel(sessionID, s, model, effort)
		if err == nil {
			// What it last said no longer holds; it says again as it starts.
			s.reported = agent.SettingsReported{}
		}
		w.mu.Unlock()
		if err == nil {
			w.notify(Change{SessionID: sessionID})
		}
		return err
	}
	old, oldEffort := s.info.Model, s.info.Effort
	s.modelChanging = true
	w.mu.Unlock()
	w.notify(Change{SessionID: sessionID})

	ctx, cancel := context.WithTimeout(context.Background(), modelTimeout)
	defer cancel()
	err := native.SetModel(ctx, model, effort)
	taken := err == nil
	w.mu.Lock()
	if taken {
		if err = ErrNoSuchSession; w.sessions[sessionID] == s {
			err = w.saveModel(sessionID, s, model, effort)
		}
	}
	w.mu.Unlock()
	if taken && err != nil {
		if back := native.SetModel(ctx, old, oldEffort); back != nil {
			w.log.Warn("the model was not put back", "session", sessionID, "error", back.Error())
		}
	}
	w.mu.Lock()
	s.modelChanging = false
	w.mu.Unlock()
	if err != nil {
		w.log.Warn("model not set", "session", sessionID, "error", err.Error())
	}
	w.notify(Change{SessionID: sessionID})
	w.advance(sessionID)
	return err
}

// saveModel records a session's model and effort. w.mu is held.
func (w *Workbench) saveModel(id string, s *session, model, effort string) error {
	if err := w.st.SetModel(id, model, effort); err != nil {
		return err
	}
	s.info.Model, s.info.Effort = model, effort
	w.log.Info("model set", "session", id, "model", model, "effort", effort, "connected", s.native != nil, "running", s.running)
	return nil
}

// ModelSource identifies the installation and sign-in used for a list.
type ModelSource struct {
	Path, Version, Auth string
	SignedOut           bool
}

// ModelList is a read-only snapshot shared by windows of the workbench.
type ModelList struct {
	Models  []agent.Model
	Loading bool
	Err     error
}

type modelListEntry struct {
	source ModelSource
	cancel context.CancelFunc
	list   ModelList
}

type ModelDemand int

const (
	// PeekModels reads only what is already cached.
	PeekModels ModelDemand = iota
	LoadModels
	// RetryModels also retries a failed request when the user opens the menu.
	RetryModels
)

// ModelList starts at most one lookup for a source and notifies all windows
// when it completes. An empty successful list is cached too.
func (w *Workbench) ModelList(kind agent.Kind, source ModelSource, demand ModelDemand) ModelList {
	w.mu.Lock()
	defer w.mu.Unlock()
	entry := w.modelLists[kind]
	if entry != nil && entry.source != source {
		entry.cancel()
		delete(w.modelLists, kind)
		entry = nil
	}
	if entry != nil && (entry.list.Err == nil || demand != RetryModels) {
		return entry.list
	}
	if w.closing || demand == PeekModels {
		return ModelList{}
	}
	if w.modelLists == nil {
		w.modelLists = make(map[agent.Kind]*modelListEntry)
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry = &modelListEntry{source: source, cancel: cancel, list: ModelList{Loading: true}}
	w.modelLists[kind] = entry
	w.pumps.Add(1)
	go func() {
		defer w.pumps.Done()
		defer cancel()
		list, err := w.Models(ctx, kind)
		w.mu.Lock()
		current := !w.closing && w.modelLists[kind] == entry
		if current {
			entry.list = ModelList{Models: list, Err: err}
		}
		w.mu.Unlock()
		if current {
			w.notify(Change{})
		}
	}()
	return entry.list
}

// watchLists has the workbench read an Agent's models and permission
// modes again when the Agent says they changed (agent.ListsChanger), as
// an ACP Agent learning them from its sessions.
func (w *Workbench) watchLists(a agent.Agent) {
	l, ok := a.(agent.ListsChanger)
	if !ok {
		return
	}
	kind := a.Kind()
	l.OnListsChanged(func() {
		if w.agent(kind) != a {
			return // replaced since
		}
		w.mu.Lock()
		if w.closing {
			w.mu.Unlock()
			return
		}
		w.forgetLists(kind)
		w.mu.Unlock()
		w.notify(Change{})
	})
}

// forgetLists drops what was read of an Agent's lists; w.mu is held.
func (w *Workbench) forgetLists(kind agent.Kind) {
	w.forgetCommands(kind)
	if entry := w.modelLists[kind]; entry != nil {
		entry.cancel()
		delete(w.modelLists, kind)
	}
	if w.listVersions == nil {
		w.listVersions = make(map[agent.Kind]int)
	}
	w.listVersions[kind]++
}

// ListsVersion changes whenever an Agent's models or modes may
// have: when it is configured again, or says they changed. A window that
// keeps them reads them again.
func (w *Workbench) ListsVersion(kind agent.Kind) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.listVersions[kind]
}
