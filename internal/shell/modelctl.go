package shell

import (
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func (s *Shell) modelsOf(kind agent.Kind, demand workbench.ModelDemand) workbench.ModelList {
	var source workbench.ModelSource
	if r := s.opts.Agents; r != nil {
		st := r.Status(kind)
		switch {
		case st.State == agents.Checking:
			return workbench.ModelList{Loading: true}
		case st.Problem == agents.ProblemUnknown:
			// Demo and test Agents are provided directly by the workbench.
		case !st.Usable():
			return workbench.ModelList{Err: &agents.UnusableError{Status: st}}
		default:
			source = workbench.ModelSource{Path: st.Path, Version: st.Version, Auth: st.Auth, SignedOut: st.State == agents.NotLoggedIn}
		}
	}
	return s.wb.ModelList(kind, source, demand)
}

// modelState is the composer's model and effort menus.
type modelState struct {
	models, efforts bool
	// query filters a long model list (modelSearchFrom); chosen is the
	// match the arrow keys are on, -1 for none.
	query  string
	chosen int
	// reveal scrolls the model in use into view, once the list shows.
	reveal bool
}

// modelSearchFrom is how many models make the menu offer a search: a
// list as long as the Cursor CLI's (49) is hard to look through.
const modelSearchFrom = 12

// matchModels are the models whose name or ID has q, any case.
func matchModels(ms []agent.Model, q string) []agent.Model {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return ms
	}
	var out []agent.Model
	for _, m := range ms {
		if strings.Contains(strings.ToLower(m.Name), q) || strings.Contains(strings.ToLower(m.ID), q) {
			out = append(out, m)
		}
	}
	return out
}

// using is the model and the effort a session runs on, as far as known:
// what was chosen, else what the Agent says it uses; m is the model of
// the list, if it is there.
type using struct {
	name, effort string
	m            *agent.Model
}

func modelInUse(x model.Session, st workbench.Status, list []agent.Model) using {
	u := using{effort: x.Effort}
	if u.effort == "" {
		u.effort = st.Effort
	}
	id := x.Model
	if id == "" {
		id = st.Model
	}
	// The model chosen by its ID; the one the Agent reported by what it
	// runs as, a named model rather than the default that runs as it.
	for i := range list {
		if m := &list[i]; m.ID == x.Model && x.Model != "" || x.Model == "" && m.Runs(st.Model) && (u.m == nil || m.ID != "") {
			u.m = m
		}
	}
	switch {
	case u.m != nil:
		u.name = u.m.Name
	case id != "":
		u.name = id
	default:
		u.name = locales.DefaultModel()
	}
	return u
}

// turnModel says when the model chosen is used, and while the Agent says it
// uses another in the running turn, which.
func turnModel(x model.Session, st workbench.Status, list []agent.Model, when string) string {
	if x.Model == "" || st.Model == "" || st.Model == x.Model {
		return when
	}
	now := st.Model
	for _, m := range list {
		if m.Runs(st.Model) {
			if m.ID == x.Model {
				return when
			}
			now = m.Name
		}
	}
	return locales.ModelThisTurn(now) + " · " + when
}

// modelControls are the composer's model and reasoning effort: menus, which
// change them from the next turn on, or in the running one where the Agent
// takes them then (workbench.Status.ModelTiming).
func (s *Shell) modelControls(c *ui.Context, x model.Session, running bool) {
	t := c.Theme()
	st := &s.modelMenu
	status := s.wb.Status(x.ID)
	canList := s.wb.TellsModels(x.Agent)
	var ms workbench.ModelList
	if canList {
		demand := workbench.PeekModels
		if st.models || x.Model != "" || status.Model != "" {
			demand = workbench.LoadModels
		}
		ms = s.modelsOf(x.Agent, demand)
	}
	u := modelInUse(x, status, ms.Models)
	// when says when a model chosen while a turn runs is used, "" without one.
	when, locked := "", status.ModelChanging
	if running {
		switch status.ModelTiming {
		case agent.ModelNextTurn:
			when = locales.ModelFromNextTurn()
		case agent.ModelNextRequest:
			when = locales.ModelFromNextRequest()
		default:
			locked = true
		}
	}
	tip := func(what string) string {
		switch {
		case status.ModelChanging:
			return locales.ErrModelChanging()
		case locked:
			return locales.ChangeAfter(what)
		case when != "":
			return withDetail(locales.ClickToChange(what), when)
		}
		return locales.ClickToChange(what)
	}
	chip := func(symbol, text, label, tooltip string, enabled bool) ui.Element {
		b := ui.Row(c).Gap(4).Padding(4, 8).Radius(8).AlignItems(ui.Center).Label(label).Tooltip(tooltip).Children(func() {
			icon(c, symbol).Size(13).Color(t.TextMuted)
			ui.Text(c, text).FontSize(12).TextColor(t.TextMuted)
		})
		if !enabled {
			b.Opacity(0.5)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		return b
	}
	if !canList {
		// The Agent tells no models: what it uses, unchangeable.
		chip("cpu", u.name, locales.ModelLabel(u.name), locales.ModelHeading(), false)
		return
	}
	mb := chip("cpu", u.name, locales.ModelLabel(u.name), tip(locales.ModelWord()), !locked)
	if mb.Clicked() && !locked {
		st.models, st.efforts = !st.models, false
		if st.models {
			st.query, st.chosen, st.reveal = "", -1, true
			demand := workbench.LoadModels
			if ms.Err != nil {
				demand = workbench.RetryModels
			}
			ms = s.modelsOf(x.Agent, demand)
		}
	}
	if locked {
		st.models, st.efforts = false, false
	}
	if when != "" {
		ui.Text(c, turnModel(x, status, ms.Models, when)).FontSize(11).TextColor(t.TextMuted).MaxLines(1).Shrink(1).MinWidth(0)
	}
	ui.Popover(c, mb, &st.models, func() {
		// The menu opens by the composer: as tall as the window has room
		// for above it, the heading and the search outside the scrolling.
		room := mb.Bounds().Y - headerBottom - 16
		ui.Column(c).Width(320).Gap(2).Padding(8).Children(func() {
			ui.Text(c, locales.ModelHeading()).Bold().TextColor(t.Text).Padding(0, 6, 4)
			switch {
			case ms.Loading:
				ui.Text(c, locales.ModelsLoading()).FontSize(12).TextColor(t.TextMuted).Padding(4, 6)
			case ms.Err != nil:
				ui.Text(c, withDetail(locales.ModelsFailed(), s.say(ms.Err))).FontSize(11).TextColor(t.Warning).Padding(4, 6)
			}
			list := ms.Models
			search := len(list) >= modelSearchFrom
			pick := func(m agent.Model) {
				s.setModel(x, m, x.Effort)
				st.models = false
			}
			// moved: the arrow keys moved the choice this frame, which
			// comes into view then, not in every frame.
			moved := false
			if search {
				room -= 44
				in := ui.TextInput(c, &st.query).Placeholder(locales.ModelSearch()).Label(locales.ModelSearch()).AutoFocus().Margin(0, 0, 4)
				if in.Changed() {
					st.chosen = -1
				}
				list = matchModels(list, st.query)
				st.chosen = min(st.chosen, len(list)-1)
				if c.Shortcut(0, ui.KeyDown) && len(list) > 0 {
					st.chosen, moved = min(st.chosen+1, len(list)-1), true
				}
				if c.Shortcut(0, ui.KeyUp) && len(list) > 0 {
					st.chosen, moved = max(st.chosen-1, 0), true
				}
				// Enter takes the choice, or the first match.
				if in.Submitted() && len(list) > 0 {
					pick(list[max(st.chosen, 0)])
					return
				}
				if len(list) == 0 {
					ui.Text(c, locales.NoModelsFound()).FontSize(12).TextColor(t.TextMuted).Padding(4, 6)
				}
			}
			ui.Scroll(c).MaxHeight(max(160, min(480, room-40))).MinWidth(0).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					for i, m := range list {
						inUse := u.m != nil && u.m.ID == m.ID
						row := pickRow(c, "m"+m.ID, locales.UseModel(m.Name), func() {
							symbol := "circle"
							if inUse {
								symbol = "checkmark.circle.fill"
							}
							icon(c, symbol).Size(14).Color(t.Accent)
							ui.Column(c).Grow(1).Children(func() {
								ui.Text(c, m.Name).TextColor(t.Text)
								if m.Description != "" {
									ui.Text(c, m.Description).FontSize(11).TextColor(t.TextMuted).MaxLines(2)
								}
							})
						})
						if i == st.chosen {
							row.Background(t.SurfaceHover)
						}
						if i == st.chosen && moved || inUse && st.reveal {
							row.ScrollIntoView()
						}
						if row.Clicked() {
							pick(m)
						}
					}
				})
			})
			if len(ms.Models) > 0 {
				st.reveal = false
			}
		})
	})
	if u.m == nil || len(u.m.Efforts) == 0 {
		return // the model takes no effort, or which it takes is unknown
	}
	effort := u.effort
	if effort == "" {
		effort = locales.ModeDefault()
	}
	eb := chip("gauge.with.dots.needle.33percent", effort, locales.EffortLabel(effort), tip(locales.EffortWord()), !locked)
	if eb.Clicked() && !locked {
		st.efforts, st.models = !st.efforts, false
	}
	ui.Popover(c, eb, &st.efforts, func() {
		ui.Column(c).Width(200).Gap(2).Padding(8).Children(func() {
			ui.Text(c, locales.EffortHeading()).Bold().TextColor(t.Text).Padding(0, 6, 4)
			for _, e := range u.m.Efforts {
				if pickRow(c, "e"+e, locales.EffortRow(e), func() {
					symbol := "circle"
					if e == u.effort {
						symbol = "checkmark.circle.fill"
					}
					icon(c, symbol).Size(14).Color(t.Accent)
					ui.Text(c, e).TextColor(t.Text).Grow(1)
					if e == u.m.DefaultEffort {
						ui.Text(c, locales.ModeDefault()).FontSize(11).TextColor(t.TextMuted)
					}
				}).Clicked() {
					s.setModel(x, *u.m, e)
					st.efforts = false
				}
			}
		})
	})
}

// setModel puts x on model m with effort, or, when m takes no such
// effort, its default one. The window does not wait for an Agent that runs;
// when it turns the model down, the one before stands.
func (s *Shell) setModel(x model.Session, m agent.Model, effort string) {
	if effort != "" && !slices.Contains(m.Efforts, effort) {
		effort = m.DefaultEffort
	}
	set := func() string {
		if err := s.wb.SetModel(x.ID, m.ID, effort); err != nil {
			return s.failed(locales.ModelFailed, err)
		}
		return ""
	}
	if !s.wb.Status(x.ID).Connected {
		if failed := set(); failed != "" {
			s.notice = failed
		}
		return
	}
	go func() {
		if failed := set(); failed != "" {
			s.later(func() { s.notice = failed })
		}
	}()
}
