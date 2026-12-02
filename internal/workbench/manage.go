package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Errors of managing workspaces and sessions.
var (
	ErrWorkspaceMissing = errors.New("the workspace's folder is missing")
	ErrPathInUse        = errors.New("the folder is another workspace")
	ErrSessionArchived  = errors.New("the session is archived")
)

// Workspace returns a workspace, also one removed.
func (w *Workbench) Workspace(id string) (model.Workspace, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.workspace(id)
}

// MoveWorkspace moves an active workspace before another, or to the end
// when before is empty.
func (w *Workbench) MoveWorkspace(id, before string) error {
	w.mu.Lock()
	from := w.workspaceIndex(id)
	if from < 0 || w.workspaces[from].Removed {
		w.mu.Unlock()
		return ErrNoSuchWorkspace
	}
	to := len(w.workspaces)
	if before != "" {
		to = w.workspaceIndex(before)
		if to < 0 || w.workspaces[to].Removed {
			w.mu.Unlock()
			return ErrNoSuchWorkspace
		}
	}
	if from < to {
		to--
	}
	if from == to {
		w.mu.Unlock()
		return nil
	}
	order := slices.Clone(w.workspaces)
	moved := order[from]
	order = slices.Delete(order, from, from+1)
	order = slices.Insert(order, to, moved)
	ids := make([]string, len(order))
	for i, ws := range order {
		ids[i] = ws.ID
	}
	err := w.st.SetWorkspaceOrder(ids)
	if err == nil {
		w.workspaces = order
	}
	w.mu.Unlock()
	if err == nil {
		w.notify(Change{})
	}
	return err
}

// RemoveWorkspace removes a workspace from the list: its sessions are
// archived, their data kept. Adding its folder again brings it back.
func (w *Workbench) RemoveWorkspace(id string) error {
	w.mu.Lock()
	i := w.workspaceIndex(id)
	if i < 0 {
		w.mu.Unlock()
		return ErrNoSuchWorkspace
	}
	ws := w.workspaces[i]
	ws.Removed = true
	if err := w.st.SetWorkspace(ws); err != nil {
		w.mu.Unlock()
		return err
	}
	if err := w.st.ArchiveWorkspace(id); err != nil {
		w.mu.Unlock()
		return err
	}
	w.workspaces[i] = ws
	for _, s := range w.sessions {
		if s.info.WorkspaceID == id {
			s.info.Archived, s.info.Pinned = true, false
		}
	}
	w.mu.Unlock()
	w.notify(Change{})
	return nil
}

func (w *Workbench) workspaceIndex(id string) int {
	for i, ws := range w.workspaces {
		if ws.ID == id {
			return i
		}
	}
	return -1
}

// Relocate points a workspace whose folder moved at where it is now. Its
// native sessions start again there, resumed, at their next message.
func (w *Workbench) Relocate(id, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s：%w", abs, ErrNotDirectory)
	}
	w.mu.Lock()
	i := w.workspaceIndex(id)
	if i < 0 {
		w.mu.Unlock()
		return ErrNoSuchWorkspace
	}
	for _, other := range w.workspaces {
		if other.ID != id && other.Path == abs && !other.Removed {
			w.mu.Unlock()
			return fmt.Errorf("%s：%w", abs, ErrPathInUse)
		}
	}
	ws := w.workspaces[i]
	ws.Path, ws.Missing = abs, false
	if err := w.st.SetWorkspace(ws); err != nil {
		w.mu.Unlock()
		return err
	}
	w.workspaces[i] = ws
	var stop []agent.Session
	for sid, s := range w.sessions {
		if s.info.WorkspaceID == id && s.native != nil && !s.running {
			stop = append(stop, w.detach(sid, s))
		}
	}
	w.mu.Unlock()
	for _, n := range stop {
		n.Close()
	}
	w.notify(Change{})
	return nil
}

// checkWorkspaces notes which workspaces' folders are gone.
func (w *Workbench) checkWorkspaces() {
	w.mu.Lock()
	missing := make(map[string]bool, len(w.workspaces))
	for _, ws := range w.workspaces {
		missing[ws.Path] = false
	}
	w.mu.Unlock()
	for path := range missing {
		fi, err := os.Stat(path)
		missing[path] = err != nil || !fi.IsDir()
	}
	changed := false
	w.mu.Lock()
	for i, ws := range w.workspaces {
		if absent, ok := missing[ws.Path]; ok && ws.Missing != absent {
			w.workspaces[i].Missing, changed = absent, true
		}
	}
	w.mu.Unlock()
	if changed {
		w.notify(Change{})
	}
}

// CheckWorkspaces looks again whether the workspaces' folders are there,
// as when the window comes to the front.
func (w *Workbench) CheckWorkspaces() { w.checkWorkspaces() }

// Rename sets a session's title. An empty title goes back to the start
// of its first message. References keep the title they were made with.
func (w *Workbench) Rename(id, title string) error {
	title = strings.TrimSpace(title)
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	manual := title != ""
	if !manual {
		if err := w.load(id, s); err != nil {
			w.mu.Unlock()
			return err
		}
		for _, m := range s.msgs {
			if m.Kind == model.UserMessage && m.Text != "" {
				title = defaultTitle(m.Text)
				break
			}
		}
	}
	if err := w.st.SetTitle(id, title, manual); err != nil {
		w.mu.Unlock()
		return err
	}
	s.info.Title, s.info.TitleManual = title, manual
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return nil
}

// SetPinned puts a session above unpinned sessions in its workspace, or
// returns it to the regular list.
func (w *Workbench) SetPinned(id string, pinned bool) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if pinned && s.info.Archived {
		w.mu.Unlock()
		return ErrSessionArchived
	}
	if err := w.st.SetPinned(id, pinned); err != nil {
		w.mu.Unlock()
		return err
	}
	s.info.Pinned = pinned
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return nil
}

// SetArchived archives a session, clearing its pin and hiding it from its
// workspace, or brings it back. Archived, it can still be read, searched
// and referenced. Unarchiving a session also restores its workspace.
func (w *Workbench) SetArchived(id string, archived bool) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if err := w.st.SetArchived(id, archived); err != nil {
		w.mu.Unlock()
		return err
	}
	s.info.Archived = archived
	if archived {
		s.info.Pinned = false
	}
	if i := w.workspaceIndex(s.info.WorkspaceID); !archived && i >= 0 && w.workspaces[i].Removed {
		ws := w.workspaces[i]
		ws.Removed = false
		if err := w.st.SetWorkspace(ws); err == nil {
			w.workspaces[i] = ws
		}
	}
	w.mu.Unlock()
	w.notify(Change{})
	return nil
}

// ReferencesTo counts the references other sessions have to a session,
// which deleting it would break.
func (w *Workbench) ReferencesTo(id string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, r := range w.refs {
		if r.SourceID == id && r.TargetID != id {
			n++
		}
	}
	return n
}

// Found is a session a search found, and where: its title (Snippet
// empty), or a message.
type Found struct {
	Session model.Session
	Snippet string
}

// SearchSessions finds the sessions, archived too, whose titles or
// messages hold text, those by title first, then the most recent: at
// most limit of them (all when limit is zero or less), and how many more
// there were. The messages are searched without holding w.mu, so that a
// long search does not hold up the sessions' events.
func (w *Workbench) SearchSessions(text string, limit int) (found []Found, more int, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, 0, nil
	}
	byText, err := w.st.SearchMessages(text)
	if err != nil {
		return nil, 0, err
	}
	lower := strings.ToLower(text)
	w.mu.Lock()
	for _, s := range w.sessions {
		if strings.Contains(strings.ToLower(s.info.Title), lower) {
			found = append(found, Found{Session: s.info})
		} else if t, ok := byText[s.info.ID]; ok {
			found = append(found, Found{Session: s.info, Snippet: t})
		}
	}
	w.mu.Unlock()
	sort.SliceStable(found, func(i, j int) bool {
		if (found[i].Snippet == "") != (found[j].Snippet == "") {
			return found[i].Snippet == ""
		}
		return found[i].Session.ActiveAt.After(found[j].Session.ActiveAt)
	})
	if limit > 0 && len(found) > limit {
		found, more = found[:limit], len(found)-limit
	}
	for i := range found {
		if found[i].Snippet != "" {
			found[i].Snippet = around(found[i].Snippet, text)
		}
	}
	return found, more, nil
}

// around is about 60 characters of text around where q is, on one line.
func around(text, q string) string {
	text = strings.Join(strings.Fields(text), " ")
	i := strings.Index(strings.ToLower(text), strings.ToLower(q))
	r := []rune(text)
	if i < 0 {
		i = 0
	}
	at := len([]rune(text[:i]))
	from, to := max(at-20, 0), min(at+40, len(r))
	s := string(r[from:to])
	if from > 0 {
		s = "…" + s
	}
	if to < len(r) {
		s += "…"
	}
	return s
}

// ModelLister is an Agent that tells its models.
type ModelLister interface {
	Models(ctx context.Context) ([]agent.Model, error)
}

// Models returns the models an Agent offers, if it tells.
func (w *Workbench) Models(ctx context.Context, kind agent.Kind) ([]agent.Model, error) {
	a := w.agent(kind)
	if l, ok := a.(ModelLister); ok {
		return l.Models(ctx)
	}
	return nil, nil
}

// Received counts the references delivered to a session.
func (w *Workbench) Received(id string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.delivered(id))
}

// TellsModels reports whether an Agent tells its models (Models); an
// Agent that can tell may say it has none to offer.
func (w *Workbench) TellsModels(kind agent.Kind) bool {
	a := w.agent(kind)
	if _, ok := a.(ModelLister); !ok {
		return false
	}
	if t, ok := a.(interface{ TellsModels() bool }); ok {
		return t.TellsModels()
	}
	return true
}

// CanCompact reports whether the adapter implements manual compaction.
func (w *Workbench) CanCompact(kind agent.Kind) bool {
	a := w.agent(kind)
	c, ok := a.(agent.CompactionSupport)
	return a != nil && (!ok || c.SupportsCompaction())
}
