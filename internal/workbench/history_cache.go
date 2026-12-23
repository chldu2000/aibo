package workbench

import (
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/model"
)

const (
	keepHistories = 5
	historyGrace  = 5 * time.Minute
)

// Selection survives window hiding. Viewing is separate because it also
// acknowledges unread messages. All cache state is protected by w.mu.
type historyCache struct {
	selected map[string]string
	recent   []string // last window left, newest first
	check    bool
}

// SelectSession pins a window's current history, including while minimized.
// An empty id releases the window's selection.
func (w *Workbench) SelectSession(window, id string) {
	w.mu.Lock()
	h := &w.history
	old := h.selected[window]
	if old == id {
		w.mu.Unlock()
		return
	}
	if h.selected == nil {
		h.selected = make(map[string]string)
	}
	delete(h.selected, window)
	if id != "" {
		h.selected[window] = id
		h.forget(id)
	}
	if s := w.sessions[old]; s != nil && !h.pinned(old) {
		s.leftAt = w.now()
		h.recent = slices.Insert(h.recent, 0, old)
	}
	dropped := w.trimHistories()
	w.mu.Unlock()
	for _, id := range dropped {
		w.notify(Change{SessionID: id, Unloaded: true})
	}
}

func (h *historyCache) pinned(id string) bool {
	for _, current := range h.selected {
		if current == id {
			return true
		}
	}
	return false
}

func (h *historyCache) forget(id string) {
	if i := slices.Index(h.recent, id); i >= 0 {
		h.recent = slices.Delete(h.recent, i, i+1)
	}
}

// trimHistories runs on selection changes and turn completion, never on
// a timer. Active sessions don't consume one of the five warm slots.
// w.mu is held. Only discard state reconstructed by load.
func (w *Workbench) trimHistories() []string {
	h := &w.history
	h.check = false
	if len(h.recent) <= keepHistories || w.closing {
		return nil
	}
	now := w.now()
	var dropped []string
	warm := 0
	h.recent = slices.DeleteFunc(h.recent, func(id string) bool {
		s := w.sessions[id]
		if s == nil || !s.loaded {
			return true
		}
		if s.running || s.starting != nil || s.retrying != nil || s.unsaved ||
			len(s.streams) != 0 || len(s.items) != 0 || len(w.pending(s)) != 0 ||
			(s.background != nil && s.background.native == s.native && s.background.pending) {
			return false
		}
		if s.native != nil && len(s.backgroundCommands) != 0 {
			return false
		}
		warm++
		if warm <= keepHistories || now.Sub(s.leftAt) < historyGrace {
			return false
		}
		s.msgs, s.markers, s.turns = nil, nil, nil
		s.sizes, s.content = nil, MessageBytes{}
		s.loaded = false
		dropped = append(dropped, id)
		return true
	})
	return dropped
}

// A failed write can leave the only complete copy in memory.
func (w *Workbench) saveMessage(id string, s *session, m model.Message) {
	w.checkMessageWrite(id, s, m.Seq, w.st.UpdateMessage(id, m))
}

func (w *Workbench) checkMessageWrite(id string, s *session, seq int, err error) {
	if err != nil {
		s.unsaved = true
		w.log.Warn("saving message", "session", id, "seq", seq, "error", err)
	}
}

// Messages returns a session's messages in order.
func (w *Workbench) Messages(id string) ([]model.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok {
		return nil, ErrNoSuchSession
	}
	if err := w.load(id, s); err != nil {
		return nil, err
	}
	out := make([]model.Message, len(s.msgs))
	for i, m := range s.msgs {
		out[i] = m.Clone()
	}
	return out, nil
}

// load fills the history cache on demand. w.mu is held.
func (w *Workbench) load(id string, s *session) error {
	if s.loaded {
		return nil
	}
	msgs, err := w.st.Messages(id)
	if err != nil {
		return err
	}
	markers, err := w.st.Markers(id)
	if err != nil {
		return err
	}
	s.msgs, s.markers, s.turns, s.loaded = msgs, nil, nil, true
	// A reference or late event can reload an evicted history without a visit.
	if !w.history.pinned(id) && !s.leftAt.IsZero() && !slices.Contains(w.history.recent, id) {
		w.history.recent = append(w.history.recent, id)
	}
	w.measureAll(s)
	for _, m := range markers {
		if m.Kind == model.TurnEnded {
			s.turns = append(s.turns, m)
		} else {
			s.markers = append(s.markers, m)
		}
	}
	return nil
}
