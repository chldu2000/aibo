package shell

import (
	"math"
	"path"
	"slices"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type workspacePanel struct {
	diffView                 *editor.DiffState
	diffFor                  workbench.GitChange
	diffValue                workbench.ChangeDiff
	change                   *workbench.GitChange
	expanded                 map[string]bool
	file                     string
	editor                   *editor.State
	previewPath, previewText string
	// folded and all are the Git page's groups folded and shown whole,
	// by their names.
	folded, all map[string]bool
}

func (s *Shell) workspacePanel(id string) *workspacePanel {
	if s.detail.workspaces == nil {
		s.detail.workspaces = make(map[string]*workspacePanel)
	}
	p := s.detail.workspaces[id]
	if p == nil {
		p = &workspacePanel{expanded: map[string]bool{}, folded: map[string]bool{}, all: map[string]bool{}}
		s.detail.workspaces[id] = p
	}
	return p
}

func (s *Shell) watchPanel(id string) {
	if s.detail.watched == id {
		return
	}
	if s.detail.release != nil {
		s.detail.release()
		s.detail.release = nil
	}
	s.detail.watched, s.detail.refresh = id, 0
	if id != "" {
		s.detail.release = s.wb.ObserveWorkspace(id)
	}
}

// showContent tells the workbench the file or the change the window shows of
// the workspace watched, "" for none, so that it keeps what it read of it.
func (s *Shell) showContent(id string) {
	file, change := "", (*workbench.GitChange)(nil)
	if id != "" {
		p := s.workspacePanel(id)
		switch s.detail.page {
		case "files":
			file = p.file
		case "git":
			change = p.change
		}
	}
	s.wb.ShowContent(s.viewer, id, file, change)
}

// shownReads sums up what the workspace's page shows: the last refresh all of
// it was read since, and why some of it may be out of date, if it may.
func (s *Shell) shownReads(id string) (refreshed uint64, stale error) {
	refreshed = math.MaxUint64
	add := func(ready bool, err error, since uint64) {
		if ready && err != nil && stale == nil {
			stale = err
		}
		refreshed = min(refreshed, since)
	}
	p := s.workspacePanel(id)
	switch {
	case s.detail.page == "git":
		r := s.wb.GitStatus(id)
		add(r.Ready, r.Err, r.Refreshed)
		if p.change != nil && p.change.Group != workbench.GitConflict && slices.Contains(r.Value.Changes, *p.change) {
			d := s.wb.Diff(id, *p.change)
			add(d.Ready, d.Err, d.Refreshed)
		}
	case p.file != "":
		r := s.wb.FilePreview(id, p.file)
		add(r.Ready, r.Err, r.Refreshed)
	default:
		var walk func(dir string)
		walk = func(dir string) {
			r := s.wb.Directory(id, dir)
			add(r.Ready, r.Err, r.Refreshed)
			for _, entry := range r.Value.Entries {
				if entry.Directory {
					if rel := path.Join(dir, entry.Name); p.expanded[rel] {
						walk(rel)
					}
				}
			}
		}
		walk(".")
	}
	return refreshed, stale
}

// refreshButton has the page read again. While it is, a spinner takes the
// place of its symbol; it can be clicked all the same.
func refreshButton(c *ui.Context, busy bool) ui.Element {
	if !busy {
		return iconButton(c, "arrow.clockwise", locales.WorkspaceRefresh())
	}
	label := locales.WorkspaceRefresh()
	return ui.Box(c).Padding(5).Radius(7).Tooltip(label).Label(label).Children(func() {
		ui.Box(c).Size(15, 15).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Spinner(c).FontSize(12).Label(locales.WorkspaceRefreshing())
		})
	})
}

// RefreshVisibleWorkspace runs on the window thread when it regains focus.
// It says nothing of it: the button did not ask.
func (s *Shell) RefreshVisibleWorkspace() {
	if id := s.detail.watched; id != "" {
		s.wb.RefreshWorkspace(id)
	}
}

// readReady reports whether there is a result to show, also while it is read
// again or after that failed, and shows why not when there is none: the
// first read runs, or the last failed, until one works out.
func readReady[T any](s *Shell, c *ui.Context, r workbench.Snapshot[T]) bool {
	if r.Ready {
		return true
	}
	if r.Err == nil {
		emptyState(c, "circle.dotted", locales.WorkspaceLoading())
	} else {
		ui.Column(c).Gap(8).Padding(40, 16).AlignItems(ui.Center).Children(func() {
			icon(c, "exclamationmark.circle").Size(24).Color(c.Theme().Warning)
			ui.Text(c, s.say(r.Err)).FontSize(12).TextColor(c.Theme().Text).TextAlign(ui.Center).Selectable()
		})
	}
	return false
}

func (s *Shell) filePage(c *ui.Context, x model.Session) {
	id := x.WorkspaceID
	p := s.workspacePanel(id)
	if p.file == "" {
		ui.Tree(c, func() { s.directoryRows(c, x, ".", p) })
		return
	}
	r := s.wb.FilePreview(id, p.file)
	if !readReady(s, c, r) {
		return
	}
	if r.Value.Truncated {
		ui.Text(c, locales.FilePreviewLimited()).TextColor(c.Theme().TextMuted)
	}
	switch {
	case p.editor == nil || p.previewPath != p.file:
		buf := editor.NewBuffer(r.Value.Text)
		buf.SetLanguage(editor.LanguageFor(p.file))
		p.editor = &editor.State{Buffer: buf, ReadOnly: true}
	case p.previewText != r.Value.Text:
		// The same file, changed: the scroll and the selection stay.
		p.editor.Buffer.Reset(r.Value.Text)
	}
	p.previewPath, p.previewText = p.file, r.Value.Text
	editor.View(c, p.editor).Grow(1).MinHeight(120).Radius(8)
}

func (s *Shell) directoryRows(c *ui.Context, x model.Session, dir string, p *workspacePanel) {
	id := x.WorkspaceID
	r := s.wb.Directory(id, dir)
	if !readReady(s, c, r) {
		return
	}
	if len(r.Value.Entries) == 0 {
		if dir == "." {
			emptyState(c, "folder", locales.DirectoryEmpty())
		} else {
			ui.Text(c, locales.DirectoryEmpty()).FontSize(12).TextColor(c.Theme().TextMuted)
		}
	}
	for _, entry := range r.Value.Entries {
		rel := path.Join(dir, entry.Name)
		c.Key(rel)
		if entry.Directory {
			open := p.expanded[rel]
			row := ui.TreeItem(c, entry.Name, &open, func() { s.directoryRows(c, x, rel, p) })
			row.ContextMenu(func(m *ui.Menu) { s.pathMenu(c, m, x, rel, true) })
			if row.Clicked() {
				open = !open
			}
			p.expanded[rel] = open
		} else {
			row := ui.TreeItem(c, entry.Name, nil, nil)
			row.ContextMenu(func(m *ui.Menu) { s.pathMenu(c, m, x, rel, false) })
			if row.Clicked() {
				p.file = rel
			}
		}
	}
	if r.Value.Truncated {
		ui.Text(c, locales.DirectoryLimited()).TextColor(c.Theme().TextMuted)
	}
}
