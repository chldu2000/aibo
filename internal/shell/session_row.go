package shell

import (
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// sessionRow is a session in the sidebar: its Agent, its title, how it
// stands; a click opens it, a right-click its menu.
func (s *Shell) sessionRow(c *ui.Context, x model.Session) ui.Element {
	t := c.Theme()
	title := sessionTitle(x)
	row := ui.Row(c).Key(x.ID).Gap(8).Padding(6, 8).Radius(7).AlignItems(ui.Center).Children(func() {
		s.agentGlyph(c, x.Agent, 18)
		ui.Text(c, title).TextColor(t.Text).MaxLines(1).Grow(1).MinWidth(0)
		if x.Pinned {
			label := locales.PinnedSession(title)
			icon(c, "pin").Size(12).Color(t.TextMuted).Label(label).Tooltip(label)
		}
		s.marks(c, x)
		if !x.ActiveAt.IsZero() {
			c.After(time.Minute) // the time shown moves on
			ui.Text(c, ago(c.Now(), x.ActiveAt)).FontSize(11).TextColor(t.TextMuted).NoWrap().Tooltip(x.ActiveAt.Format("2006-01-02 15:04"))
		}
	})
	if x.Pinned {
		row.Focusable().Role(ui.RoleButton).Label(title)
	}
	if x.ID == s.current {
		row.Background(t.SurfacePressed)
	} else if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	// The last words, read only for the row under the pointer.
	if row.Hovered() {
		if s.side.previewID != x.ID {
			s.side.previewID = x.ID
			s.side.previewText = oneLine(s.wb.LastWords(x.ID), 160)
		}
		if s.side.previewText != "" {
			row.Tooltip(s.side.previewText)
		}
	}
	if row.Clicked() {
		s.selectSession(x.ID)
	}
	row.ContextMenu(func(m *ui.Menu) { s.sessionMenu(m, x) })
	return row
}

type sessionDrag struct{ id, workspaceID string }

func (s *Shell) pinnedSessionRow(c *ui.Context, pins []model.Session, at int) {
	x := pins[at]
	row := s.sessionRow(c, x).Drag(sessionDrag{x.ID, x.WorkspaceID})
	if row.Dragging() {
		row.Opacity(0.5)
	}
	if drag, over := ui.DragOver[sessionDrag](row); over {
		if before := sessionDropIndex(pins, drag, at); before >= 0 {
			row.Children(func() { sidebarInsertionLine(c, before == at) })
		}
	}
	if drag, dropped := ui.Drop[sessionDrag](row); dropped {
		if before := sessionDropIndex(pins, drag, at); before >= 0 {
			s.moveSession(drag.id, pins, before)
		}
	}
}

func sessionDropIndex(pins []model.Session, drag sessionDrag, target int) int {
	if drag.workspaceID != pins[target].WorkspaceID {
		return -1
	}
	from := slices.IndexFunc(pins, func(x model.Session) bool { return x.ID == drag.id })
	return sidebarDropIndex(from, target)
}

func (s *Shell) moveSession(id string, pins []model.Session, before int) {
	var next string
	if before < len(pins) {
		next = pins[before].ID
	}
	if err := s.wb.MoveSession(id, next); err != nil {
		s.notice = s.failed(locales.MoveSessionFailed, err)
	}
}

func (s *Shell) sessionOrderMenu(m *ui.Menu, x model.Session) {
	pins := slices.DeleteFunc(s.wb.Sessions(), func(y model.Session) bool {
		return !y.Pinned || y.Archived || y.WorkspaceID != x.WorkspaceID
	})
	at := slices.IndexFunc(pins, func(y model.Session) bool { return y.ID == x.ID })
	if at < 0 {
		return
	}
	if m.Item(locales.MoveSessionUp()).Disabled(at == 0).Chosen() {
		s.moveSession(x.ID, pins, at-1)
	}
	if m.Item(locales.MoveSessionDown()).Disabled(at == len(pins)-1).Chosen() {
		s.moveSession(x.ID, pins, at+2)
	}
}

// sessionMenu is what can be done with a session, the same in its row's
// menu and the header's "…": what its Agent or the app cannot do is left
// out, and compacting waits for the turn to end.
func (s *Shell) sessionMenu(m *ui.Menu, x model.Session) {
	s.syncMenu(m, x)
	if s.wb.CanCompact(x.Agent) && !readOnlyImport(x) && m.Item(locales.Compact()).Disabled(s.wb.Status(x.ID).Running).Chosen() {
		// Without waiting for the Agent to start.
		err := s.wb.CompactAsync(x.ID, func(err error) {
			if err != nil {
				s.later(func() { s.sendFailed(err) })
			}
		})
		if err != nil {
			s.notice = s.say(err)
		}
	}
	if g := s.wb.Goal(x.ID); g.Support.Goals && !g.Goal.Open() && m.Item(locales.GoalMenu()).Chosen() {
		s.goTo(x.ID, 0, 0)
		s.writeGoal(x.ID)
	}
	if m.Item(locales.AskAsideMenu()).Chosen() {
		s.goTo(x.ID, 0, 0)
		s.openAside(x.ID, 0, 0)
	}
	if m.Item(locales.RenameMenu()).Chosen() {
		s.side.renaming, s.side.newTitle = x.ID, x.Title
	}
	if !x.Archived {
		label := locales.PinSession()
		if x.Pinned {
			label = locales.UnpinSession()
		}
		if m.Item(label).Chosen() {
			if err := s.wb.SetPinned(x.ID, !x.Pinned); err != nil {
				s.notice = s.failed(locales.ChangeSessionPinFailed, err)
			}
		}
		if x.Pinned {
			s.sessionOrderMenu(m, x)
		}
	}
	archive := locales.Archive()
	if x.Archived {
		archive = locales.Unarchive()
	}
	if m.Item(archive).Chosen() {
		if err := s.wb.SetArchived(x.ID, !x.Archived); err != nil {
			s.notice = s.say(err)
		}
	}
	if s.opts.OpenWindow != nil && m.Item(locales.OpenInWindow()).Chosen() {
		s.opts.OpenWindow(x.ID)
	}
	m.Separator()
	if m.Item(locales.DeleteMenu()).Chosen() {
		s.side.deleting = x.ID
	}
}

// marks are how a session stands, in the sidebar: waiting for approval,
// running, needing attention, and the references it received.
func (s *Shell) marks(c *ui.Context, x model.Session) {
	t := c.Theme()
	st := s.wb.Status(x.ID)
	dot := func(ink ui.Color, label, tip string) {
		ui.Box(c).Size(8, 8).Radius(4).Background(ink).Label(label).Tooltip(tip)
	}
	switch {
	case st.Approvals > 0:
		label := locales.PendingCount(st.Approvals)
		ui.Box(c).Height(16).MinWidth(16).Padding(0, 5).Radius(8).AlignItems(ui.Center).Justify(ui.Center).Background(t.Warning).Label(label).Tooltip(label).Children(func() {
			ui.Textf(c, "%d", st.Approvals).FontSize(10).Bold().TextColor(ui.RGBA(255, 255, 255, 1))
		})
	case st.Running:
		ui.Spinner(c).FontSize(11).Label(locales.Running()).Tooltip(locales.Running())
	case st.Error != nil || st.ResumeFailed != nil || st.NeedsLogin:
		dot(t.Danger, locales.FailedMark(), firstOf(s.say(st.ResumeFailed), s.say(st.Error), locales.AgentSignedOut(s.agentName(x.Agent))))
	case st.Unread:
		dot(t.Accent, locales.Unread(), locales.Unread())
	}
	readOnlyMark(c, x)
	if m := s.modeOf(x); m.Risk == agent.Danger && !readOnlyImport(x) {
		ui.Box(c).Label(m.Name + " · " + sessionTitle(x)).Tooltip(withDetail(m.Name, modeDescription(x.Agent, m))).Children(func() {
			icon(c, "exclamationmark.shield").Size(12).Color(t.Warning)
		})
	}
	if n := s.wb.Received(x.ID); n > 0 {
		ui.Text(c, locales.RefsCount(n)).FontSize(11).TextColor(t.TextMuted).Tooltip(locales.RefsReceived(n))
	}
}

// readOnlyMark says of an imported session, in the lists, that it can only be
// read.
func readOnlyMark(c *ui.Context, x model.Session) {
	if readOnlyImport(x) {
		ui.Text(c, locales.ImportedReadOnly()).FontSize(11).TextColor(c.Theme().TextMuted).NoWrap().
			Label(locales.ImportedReadOnlyMark(sessionTitle(x))).Tooltip(locales.ImportedNote())
	}
}

func firstOf(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}
