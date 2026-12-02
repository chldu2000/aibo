package shell

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// starter is the new-session dialog: open, and why it opened when the
// Agent at hand could not start one.
type starter struct {
	open bool
	why  string
	// workspace is the one chosen, filter what narrows the list.
	workspace, filter string
	// agent is the Agent chosen with the keys, "" for the one at hand;
	// onAgents is set while ↑ and ↓ move through the Agents, not the
	// workspaces. atEnd is whether the filter's caret was at its end as
	// last shown, where → goes to the Agents.
	agent    agent.Kind
	onAgents bool
	atEnd    bool
	// ref, when set, is the session whose selection the new session is
	// to receive: choosing an Agent previews the reference instead.
	ref string
}

// newSessionBar is the sidebar's way to start a session: "New session"
// starts one like the session at hand, the button beside it chooses where
// and with which Agent.
func (s *Shell) newSessionBar(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		b := ui.Row(c).Key("new").Gap(6).Padding(6, 10).Radius(8).Grow(1).AlignItems(ui.Center).
			Background(veil(c, 0.05)).Label(locales.WithShortcut(locales.NewSessionHere(), cmdKey("N"))).Tooltip(locales.WithShortcut(locales.NewSessionHere(), cmdKey("N"))).Cursor(ui.CursorPointer).Children(func() {
			icon(c, "square.and.pencil").Size(14).Color(t.Text)
			ui.Text(c, locales.NewSession()).FontSize(13).TextColor(t.Text)
		})
		if b.Hovered() {
			b.Background(veil(c, 0.09))
		}
		if b.Clicked() {
			s.startLikeThis()
		}
		if iconButton(c, "chevron.down", locales.WithShortcut(locales.NewSessionChoose(), shiftCmdKey("N"))).Clicked() {
			s.openStarter("")
		}
	})
}

// newSessionKeys are ⌘N, a session like the one at hand, and ⇧⌘N, one
// chosen; not in a session's own window.
func (s *Shell) newSessionKeys(c *ui.Context) {
	if s.opts.Only != "" {
		return
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyN) {
		s.openStarter("")
	} else if c.Shortcut(ui.Cmd, ui.KeyN) {
		s.startLikeThis()
	}
}

// startLikeThis starts a session in the workspace of the open session,
// with its Agent; with none open, of the session last active. With none,
// or a workspace gone or an Agent that cannot start, it asks.
func (s *Shell) startLikeThis() {
	x, ok := s.wb.Session(s.current)
	if !ok {
		for _, y := range s.wb.Sessions() {
			if !y.Archived && (!ok || y.ActiveAt.After(x.ActiveAt)) {
				x, ok = y, true
			}
		}
	}
	if !ok {
		s.openStarter("")
		return
	}
	ws := s.workspaceOf(x)
	if ws.ID == "" || ws.Missing {
		s.openStarter("")
		return
	}
	if usable, why := s.agentOK(x.Agent); !usable {
		s.openStarter(locales.AgentUnusable(s.agentName(x.Agent), why))
		return
	}
	s.newSession(ws, x.Agent)
}

// openStarter opens the new-session dialog on the open session's
// workspace, saying why when it is not starting one directly.
func (s *Shell) openStarter(why string) {
	st := starter{open: true, why: why}
	if x, ok := s.wb.Session(s.current); ok {
		st.workspace = x.WorkspaceID
	}
	s.starter = st
}

// starterDialog chooses where a new session starts, in two columns: the
// workspaces, which a filter narrows, and the Agents for the one chosen,
// those that cannot start grayed. Choosing an Agent starts the session.
func (s *Shell) starterDialog(c *ui.Context) {
	if !s.starter.open {
		return
	}
	t := c.Theme()
	st := &s.starter
	open := true
	// start starts the session chosen, or, for a reference, previews it.
	start := func(ws model.Workspace, kind agent.Kind) {
		if st.ref != "" {
			s.referToNew(st.ref, ws, kind)
		} else {
			s.newSession(ws, kind)
		}
		open = false
	}
	title, choice := locales.NewSession(), func(a workbench.AgentInfo) string { return locales.NewSessionWith(a.Name) }
	if st.ref != "" {
		title, choice = locales.RefToNew(), func(a workbench.AgentInfo) string { return locales.RefToNewWith(a.Name) }
	}
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(560).Gap(10).Children(func() {
			ui.Text(c, title).Bold().TextColor(t.Text)
			if st.why != "" {
				ui.Text(c, st.why).FontSize(12).TextColor(t.Warning)
			}
			var all, shown []model.Workspace
			for _, ws := range s.wb.Workspaces() {
				if ws.Missing {
					continue
				}
				all = append(all, ws)
				q := strings.ToLower(strings.TrimSpace(st.filter))
				if q == "" || strings.Contains(strings.ToLower(workspaceName(ws)), q) || strings.Contains(strings.ToLower(ws.Path), q) {
					shown = append(shown, ws)
				}
			}
			if len(all) == 0 {
				ui.Text(c, locales.NoWorkspaces()).FontSize(12).TextColor(t.TextMuted)
				if ui.Button(c, locales.AddWorkspaceMenu()).Clicked() {
					open = false
					s.addWorkspace()
				}
				return
			}
			// The one chosen stays chosen while the filter shows it; else
			// the first shown is.
			chosen, ok := model.Workspace{}, false
			for _, ws := range shown {
				if ws.ID == st.workspace {
					chosen, ok = ws, true
				}
			}
			if !ok && len(shown) > 0 {
				chosen, ok = shown[0], true
				st.workspace = chosen.ID
			}
			// The Agent chosen stays chosen while it can start a session;
			// else the one at hand is.
			kind, usable := st.agent, false
			var kinds []agent.Kind
			for _, a := range s.wb.Agents() {
				if can, _ := s.agentOK(a.Kind); can {
					kinds = append(kinds, a.Kind)
					usable = usable || a.Kind == kind
				}
			}
			if !usable {
				kind, usable = s.starterAgent()
				st.agent = ""
			}
			st.onAgents = st.onAgents && ok && usable
			// ← and → move between the workspaces and the Agents, ↑ and ↓
			// through those at hand; Enter starts the session with the
			// workspace and Agent chosen.
			if step := keyStep(c); step != 0 {
				switch {
				case st.onAgents:
					i := max(slices.Index(kinds, kind), 0)
					kind = kinds[min(max(i+step, 0), len(kinds)-1)]
					st.agent = kind
				case ok:
					for i, ws := range shown {
						if ws.ID == chosen.ID {
							chosen = shown[min(max(i+step, 0), len(shown)-1)]
							break
						}
					}
					st.workspace = chosen.ID
				}
			}
			ui.Row(c).Gap(12).AlignItems(ui.Stretch).Height(320).Children(func() {
				ui.Column(c).Width(220).Gap(6).Children(func() {
					filter := ui.TextInput(c, &st.filter).Placeholder(locales.FilterWorkspaces()).Label(locales.FilterWorkspaces()).AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							switch {
							case k.Mods != 0:
								return false
							case k.Key == ui.KeyRight && !st.onAgents && st.atEnd && ok && usable:
								st.onAgents = true
								return true
							case k.Key == ui.KeyLeft && st.onAgents:
								st.onAgents = false
								return true
							}
							return false
						})
					anchor, caret := filter.TextAnchorCaret()
					st.atEnd = anchor == caret && caret == utf8.RuneCountInString(st.filter)
					if filter.Submitted() && ok && usable {
						start(chosen, kind)
					}
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Gap(1).Children(func() {
							if len(shown) == 0 {
								ui.Text(c, locales.NoWorkspaceMatches()).FontSize(12).TextColor(t.TextMuted).Padding(6, 8)
							}
							for _, ws := range shown {
								row := ui.Row(c).Key(ws.ID).Gap(8).Padding(6, 8).Radius(7).AlignItems(ui.Center).Label(locales.PickWorkspace(workspaceName(ws))).Tooltip(ws.Path).Cursor(ui.CursorPointer).Children(func() {
									icon(c, "folder").Size(13).Color(t.TextMuted)
									ui.Text(c, workspaceName(ws)).TextColor(t.Text).MaxLines(1).Grow(1).MinWidth(0)
								})
								switch {
								case ws.ID == chosen.ID && !st.onAgents:
									row.Background(t.SurfacePressed)
								case ws.ID == chosen.ID, row.Hovered():
									row.Background(t.SurfaceHover)
								}
								if row.Clicked() {
									st.workspace, st.onAgents = ws.ID, false
								}
							}
						})
					})
				})
				ui.Box(c).Width(1).Background(t.Border)
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					if !ok {
						return
					}
					ui.Text(c, workspaceName(chosen)).Bold().TextColor(t.Text).MaxLines(1)
					ui.Text(c, chosen.Path).FontSize(11).TextColor(t.TextMuted).MaxLines(1).TruncateMiddle()
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Gap(1).Children(func() {
							var at agent.Kind
							if st.onAgents {
								at = kind
							}
							s.agentChoices(c, at, choice, func(kind agent.Kind) { start(chosen, kind) })
						})
					})
					if usable {
						ui.Text(c, locales.EnterStarts(s.agentName(kind))).FontSize(11).TextColor(t.TextMuted)
						ui.Text(c, locales.StarterKeys()).FontSize(11).TextColor(t.TextMuted)
					}
				})
			})
			ui.Row(c).Children(func() {
				ui.Spacer(c)
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
			})
		})
	})
	if !open {
		s.starter = starter{}
	}
}

// keyStep is -1 for ↑ and 1 for ↓ this frame, else 0.
func keyStep(c *ui.Context) int {
	switch {
	case c.Shortcut(0, ui.KeyUp):
		return -1
	case c.Shortcut(0, ui.KeyDown):
		return 1
	}
	return 0
}

// starterAgent is the Agent Enter starts a session with: the open
// session's, else the first that can.
func (s *Shell) starterAgent() (agent.Kind, bool) {
	if x, ok := s.wb.Session(s.current); ok {
		if usable, _ := s.agentOK(x.Agent); usable {
			return x.Agent, true
		}
	}
	for _, a := range s.wb.Agents() {
		if usable, _ := s.agentOK(a.Kind); usable {
			return a.Kind, true
		}
	}
	return "", false
}
