package shell

import (
	"fmt"
	"github.com/chldu2000/aibo/locales"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// selection is a session's selection mode: the user chooses whole
// messages (click, Shift-click, Cmd-click, drag, Cmd+A) to reference or
// copy them. The choice is always one range: when it has gaps, they are
// filled, and the user is told.
type selection struct {
	on     bool
	chosen ui.Selection[int] // by sequence number
	// filled is set when the last change of the choice had gaps that
	// were filled, until the choice changes again.
	filled   bool
	from, to int
	// sending shows the targets, which query narrows; target, once
	// picked, the preview.
	sending bool
	query   string
	target  *target
}

// recentTurns is how many turns selection mode starts with chosen.
const recentTurns = 3

// target is where the reference goes: an existing session, or a new one
// of an Agent in a workspace.
type target struct {
	sessionID   string
	agent       agent.Kind
	workspaceID string
	label       string
	brief       string
}

// startSelecting turns selection mode on for the open session, with its
// last few turns chosen.
func (s *Shell) startSelecting(v *sessionView) {
	v.sel = selection{on: true}
	v.list.Selection = &v.sel.chosen
	v.list.DragSelect = true
	v.list.FollowEnd = false
	if from, to, ok := v.recent(recentTurns); ok {
		v.choose(from, to)
	}
}

// recent is the range of the last n turns that have ended
// (model.TurnGroups): from the first message of the first of them (or the
// session's start), to the last message that has ended. Tool calls do not count as turns; those
// within the turns are in the range.
func (v *sessionView) recent(n int) (from, to int, ok bool) {
	last := -1
	for i, m := range v.msgs {
		if !m.State.Ended() {
			break
		}
		last = i
	}
	if last < 0 {
		return 0, 0, false
	}
	groups := model.TurnGroups(v.msgs)
	seen := map[int]bool{}
	first := last
	for i := last; i >= 0; i-- {
		if !seen[groups[i]] {
			if len(seen) == n {
				break
			}
			seen[groups[i]] = true
		}
		first = i
	}
	return v.msgs[first].Seq, v.msgs[last].Seq, true
}

func (s *Shell) stopSelecting(v *sessionView) {
	v.sel = selection{}
	v.list.Selection = nil
	v.list.DragSelect = false
	v.list.FollowEnd = true
}

// normalize makes the choice one range, filling its gaps.
func (v *sessionView) normalize() {
	sel := &v.sel
	seqs := slices.Collect(sel.chosen.All())
	from, to, filled := refs.Normalize(seqs)
	if from == sel.from && to == sel.to && !filled {
		return
	}
	if filled {
		for _, m := range v.msgs {
			if m.Seq > from && m.Seq < to {
				sel.chosen.Add(m.Seq)
			}
		}
	}
	sel.from, sel.to, sel.filled = from, to, filled
}

// choose makes the choice messages from..to.
func (v *sessionView) choose(from, to int) {
	v.sel.chosen.Clear()
	for _, m := range v.msgs {
		if m.Seq >= from && m.Seq <= to {
			v.sel.chosen.Add(m.Seq)
		}
	}
	v.sel.from, v.sel.to, v.sel.filled = from, to, false
}

// wholeTurns widens the choice to all the messages of the turns it touches
// (model.TurnGroups).
func (v *sessionView) wholeTurns() {
	groups := model.TurnGroups(v.msgs)
	touched := map[int]bool{}
	for i, m := range v.msgs {
		if m.Seq >= v.sel.from && m.Seq <= v.sel.to {
			touched[groups[i]] = true
		}
	}
	from, to := v.sel.from, v.sel.to
	for i, m := range v.msgs {
		if touched[groups[i]] {
			from, to = min(from, m.Seq), max(to, m.Seq)
		}
	}
	v.choose(from, to)
}

// copyText is the chosen messages, from the data, for the clipboard.
func (s *Shell) copyText(x model.Session, v *sessionView) string {
	var b strings.Builder
	for _, m := range v.msgs {
		if !v.sel.chosen.Has(m.Seq) {
			continue
		}
		role := locales.RoleUser()
		if m.Kind != model.UserMessage {
			role = s.agentName(x.Agent)
		}
		fmt.Fprintf(&b, "### [%d] %s\n\n%s\n\n", m.Seq, role, strings.TrimRight(m.Text, "\n"))
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// selectionBar takes the composer's place in selection mode.
func (s *Shell) selectionBar(c *ui.Context, x model.Session, v *sessionView) {
	t := c.Theme()
	v.normalize()
	sel := &v.sel
	// Esc leaves what is open, the innermost first: the preview, the
	// targets, then selection mode.
	// While the new-session dialog chooses a target, its Esc is its own, as
	// is the import dialog's.
	if !s.starter.open && s.importer == nil && c.Shortcut(0, ui.KeyEscape) {
		switch {
		case sel.target != nil:
			sel.target = nil
		case sel.sending:
			sel.sending = false
		default:
			s.stopSelecting(v)
			return
		}
	}
	n := sel.chosen.Len()
	ui.Column(c).Gap(8).Padding(10, 12).Radius(18).Grow(1).MaxWidth(streamWidth).Material(glass.Glass{}).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if n == 0 {
				ui.Text(c, locales.SelectHint()).TextColor(t.TextMuted)
			} else {
				ui.Text(c, locales.Selected(refs.Range(sel.from, sel.to), n)).Bold().TextColor(t.Text)
				if sel.filled {
					ui.Text(c, locales.FilledGaps()).FontSize(12).TextColor(t.Warning)
				}
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if ui.Button(c, locales.SelectAll()).Clicked() && len(v.msgs) > 0 {
				v.choose(v.msgs[0].Seq, v.msgs[len(v.msgs)-1].Seq)
			}
			if ui.Button(c, locales.SelectTurns()).Disabled(n == 0).Clicked() && n > 0 {
				v.wholeTurns()
			}
			s.copyTextButton(c, locales.Copy(), n == 0, func() string { return s.copyText(x, v) })
			if ui.Button(c, locales.AskAsideSelected()).Disabled(n == 0).Clicked() && n > 0 {
				from, to := sel.from, sel.to
				s.stopSelecting(v)
				s.openAside(x.ID, from, to)
				return
			}
			ui.Spacer(c)
			if ui.Button(c, locales.Cancel()).Clicked() {
				s.stopSelecting(v)
				return
			}
			send := ui.PrimaryButton(c, locales.SendTo()).Disabled(n == 0)
			if send.Clicked() && n > 0 {
				sel.sending, sel.target = !sel.sending, nil
			}
			ui.Popover(c, send, &sel.sending, func() {
				if sel.target == nil {
					s.targets(c, x, v)
				} else {
					s.preview(c, x, v)
				}
			})
		})
	})
}

// pickTarget previews the brief the choice would give tg, which the
// popover then shows.
func (s *Shell) pickTarget(src model.Session, v *sessionView, tg target) {
	brief, err := s.wb.PreviewBrief(src.ID, v.sel.from, v.sel.to, workbench.Target{SessionID: tg.sessionID, Agent: tg.agent, WorkspaceID: tg.workspaceID})
	if err != nil {
		v.sel.sending = false
		s.notice = s.failed(locales.CannotReference, err)
		return
	}
	tg.brief = brief
	v.sel.target = &tg
	v.sel.sending = true
}

// targetSessions are the sessions the choice can go to, besides its own:
// those not archived that can be sent to, the most recently active first,
// narrowed by query on their titles and the names of their workspaces.
func (s *Shell) targetSessions(src model.Session, query string, names map[string]string) []model.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []model.Session
	for _, x := range s.wb.Sessions() {
		if x.ID == src.ID || x.Archived || readOnlyImport(x) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sessionTitle(x)), q) && !strings.Contains(strings.ToLower(names[x.WorkspaceID]), q) {
			continue
		}
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b model.Session) int { return b.ActiveAt.Compare(a.ActiveAt) })
	return out
}

// targets lists where the choice can go: the session itself, the other
// sessions, which a filter narrows, and a new session, chosen as the
// new-session dialog chooses one.
func (s *Shell) targets(c *ui.Context, src model.Session, v *sessionView) {
	t := c.Theme()
	ui.Column(c).Width(360).Gap(2).Padding(10).Children(func() {
		ui.Text(c, locales.ReferenceRangeTo(refs.Range(v.sel.from, v.sel.to))).Bold().TextColor(t.Text).Padding(0, 6, 6)
		// The session itself: to find again what its Agent compacted away.
		if !readOnlyImport(src) && pickRow(c, "self", locales.RefToThis(), func() {
			s.agentGlyph(c, src.Agent, 16)
			ui.Text(c, locales.ThisSessionRow()).TextColor(t.Text).Grow(1)
		}).Clicked() {
			s.pickTarget(src, v, target{sessionID: src.ID, agent: src.Agent, workspaceID: src.WorkspaceID, label: locales.ThisSession()})
		}
		ui.TextInput(c, &v.sel.query).Placeholder(locales.FilterSessions()).Label(locales.FilterSessions()).AutoFocus().Margin(6, 0)
		names := map[string]string{}
		for _, ws := range s.wb.Workspaces() {
			names[ws.ID] = workspaceName(ws)
		}
		ui.Scroll(c).MaxHeight(280).MinWidth(0).Children(func() {
			ui.Column(c).Gap(1).Children(func() {
				sessions := s.targetSessions(src, v.sel.query, names)
				if len(sessions) == 0 {
					ui.Text(c, locales.NoSessionMatches()).FontSize(12).TextColor(t.TextMuted).Padding(6, 8)
				}
				for _, x := range sessions {
					row := pickRow(c, x.ID, locales.RefTo(sessionTitle(x)), func() {
						s.agentGlyph(c, x.Agent, 16)
						ui.Text(c, sessionTitle(x)).TextColor(t.Text).MaxLines(1).Grow(1).MinWidth(0)
						ui.Text(c, names[x.WorkspaceID]).FontSize(11).TextColor(t.TextMuted).MaxLines(1).Shrink(1).MinWidth(0)
					})
					if row.Clicked() {
						s.pickTarget(src, v, target{sessionID: x.ID, agent: x.Agent, workspaceID: x.WorkspaceID, label: locales.QuotedTitle(sessionTitle(x))})
					}
				}
			})
		})
		ui.Box(c).Height(1).Background(t.Border).Margin(6, 0)
		if pickRow(c, "new", locales.RefToNew(), func() {
			icon(c, "square.and.pencil").Size(14).Color(t.Text)
			ui.Text(c, locales.NewSessionRow()).TextColor(t.Text).Grow(1)
		}).Clicked() {
			// The dialog takes the popover's place, which comes back with
			// the preview once an Agent is chosen.
			v.sel.sending = false
			s.openStarter("")
			s.starter.ref = src.ID
		}
	})
}

// referToNew previews the choice of session srcID going to a new session
// of kind in ws, chosen in the new-session dialog.
func (s *Shell) referToNew(srcID string, ws model.Workspace, kind agent.Kind) {
	src, ok := s.wb.Session(srcID)
	v := s.views[srcID]
	if !ok || v == nil || !v.sel.on {
		return
	}
	s.pickTarget(src, v, target{agent: kind, workspaceID: ws.ID, label: locales.NewSessionOf(s.agentName(kind), workspaceName(ws))})
}

func pickRow(c *ui.Context, key, label string, children func()) ui.Element {
	t := c.Theme()
	row := ui.Row(c).Key(key).Gap(8).Padding(6, 8).Radius(7).AlignItems(ui.Center).Label(label).Children(children)
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	return row
}

// preview shows the brief the target's Agent will get, before the
// reference is made.
func (s *Shell) preview(c *ui.Context, src model.Session, v *sessionView) {
	t := c.Theme()
	tg := v.sel.target
	ui.Column(c).Width(560).Gap(10).Padding(14).Children(func() {
		ui.Text(c, locales.RefTo(tg.label)).Bold().TextColor(t.Text)
		ui.Text(c, locales.PreviewExplain()).FontSize(12).TextColor(t.TextMuted)
		ui.Scroll(c).MaxHeight(320).Radius(10).Background(t.Surface).Children(func() {
			ui.Text(c, tg.brief).Font("Menlo").FontSize(11).TextColor(t.Text).Selectable().Padding(10)
		})
		ui.Row(c).Gap(6).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, locales.Back()).Clicked() {
				v.sel.target = nil
			}
			if ui.PrimaryButton(c, locales.Reference()).Clicked() {
				s.confirm(src, v)
			}
		})
	})
}

// confirm makes the reference, a draft in the target's composer, and
// opens the target.
func (s *Shell) confirm(src model.Session, v *sessionView) {
	tg := v.sel.target
	targetID := tg.sessionID
	if targetID == "" {
		x, err := s.wb.NewSession(tg.workspaceID, tg.agent, "")
		if err != nil {
			s.notice = s.failed(locales.NewSessionFailed, err)
			return
		}
		targetID = x.ID
	}
	if _, err := s.wb.ReferenceRange(src.ID, v.sel.from, v.sel.to, targetID); err != nil {
		s.notice = s.failed(locales.ReferenceFailed, err)

		return
	}
	s.stopSelecting(v)
	s.goTo(targetID, 0, 0)
}
