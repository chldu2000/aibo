package shell

import (
	"errors"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// The goal under the header: what the Agent keeps working at, where it is,
// and what can be done with it (workbench.GoalState).

// goalEdit is a goal being written, for one session.
type goalEdit struct {
	session, text string
	focus         bool
}

// writeGoal opens the field for a goal of the session.
func (s *Shell) writeGoal(id string) {
	s.goal = &goalEdit{session: id, focus: true}
}

// goalBar shows the goal of session x, or the field for one, at the top of
// the messages, right of which rail is taken.
func (s *Shell) goalBar(c *ui.Context, x model.Session, v *sessionView, rail float32) {
	g := s.wb.Goal(x.ID)
	edit := s.goal
	if edit != nil && (edit.session != x.ID || g.Goal.Open()) {
		edit = nil
	}
	if g.Goal == nil && edit == nil {
		v.goalHeight = 0
		return
	}
	t := c.Theme()
	bar := ui.Row(c).Key("goal").Absolute().Top(headerBottom + 8).Left(16).Right(16 + rail).Justify(ui.Center).Children(func() {
		ui.Column(c).Gap(6).Padding(8, 12).Radius(14).Grow(1).MaxWidth(streamWidth).MinWidth(0).Material(glass.Glass{}).Children(func() {
			if edit != nil {
				s.goalEditor(c, x, edit)
				return
			}
			s.goalRow(c, x, g)
			for _, line := range goalNotes(g, s.wb.Status(x.ID).Running) {
				ui.Text(c, line).FontSize(11).TextColor(t.TextMuted).Selectable()
			}
			if g.Err != nil {
				ui.Text(c, s.failed(locales.GoalFailed, g.Err)).FontSize(11).TextColor(t.Warning).Selectable()
			}
		})
	})
	if h := bar.Bounds().H; h != v.goalHeight {
		// The messages take the new room in the next frame.
		v.goalHeight = h
		c.After(0)
	}
}

// goalRoom is the room above the messages for the goal.
func goalRoom(v *sessionView) float32 {
	if v.goalHeight == 0 {
		return 0
	}
	return v.goalHeight + 8
}

func (s *Shell) goalRow(c *ui.Context, x model.Session, g workbench.GoalState) {
	t := c.Theme()
	running := s.wb.Status(x.ID).Running
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		color := t.TextMuted
		switch g.Goal.Status {
		case agent.GoalActive:
			color = t.Accent
		case agent.GoalBlocked, agent.GoalLimited:
			color = t.Warning
		}
		icon(c, "flag").Size(13).Color(color)
		ui.Text(c, goalWords(g)).FontSize(12).Bold().TextColor(color).NoWrap()
		ui.Text(c, oneLine(g.Goal.Text, 300)).FontSize(13).TextColor(t.Text).MaxLines(1).Grow(1).Shrink(1).MinWidth(0).Tooltip(g.Goal.Text)
		if g.Changing {
			return
		}
		button := func(label string, do func(string, func(error)) error) {
			if ui.Button(c, label).Clicked() {
				s.goalDo(x.ID, do)
			}
		}
		switch {
		case !g.Goal.Open():
			button(locales.GoalDismiss(), s.wb.ClearGoalAsync)
			return
		case g.Support.Pauses && (g.Goal.Status == agent.GoalActive || g.Held):
			button(locales.GoalPause(), s.wb.PauseGoalAsync)
		case g.Support.Pauses && !running:
			button(locales.GoalResume(), s.wb.ResumeGoalAsync)
		}
		if g.Support.Pauses || !running {
			button(locales.GoalClear(), s.wb.ClearGoalAsync)
		}
	})
}

// goalDo carries out an operation on the goal, without waiting for the Agent.
// Why one that the bar shows failed is there; any other is a notice.
func (s *Shell) goalDo(id string, do func(string, func(error)) error) {
	tell := func(err error) {
		var message *workbench.DeliveryError // shown with its message
		if err != nil && !errors.As(err, &message) && (s.wb.Goal(id).Goal == nil || s.wb.Goal(id).Err == nil) {
			s.sendFailed(err)
		}
	}
	tell(do(id, func(err error) { s.later(func() { tell(err) }) }))
}

func (s *Shell) goalEditor(c *ui.Context, x model.Session, e *goalEdit) {
	t := c.Theme()
	ui.Text(c, locales.GoalNew()).FontSize(12).Bold().TextColor(t.Text)
	in := ui.TextArea(c, &e.text).Label(locales.GoalField()).Placeholder(locales.GoalHint()).MinHeight(44).MaxHeight(140)
	if e.focus {
		in.Focus()
		e.focus = false
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		how := locales.GoalPausable()
		if !s.wb.Goal(x.ID).Support.Pauses {
			how = locales.GoalNotPausable()
		}
		ui.Text(c, how).FontSize(11).TextColor(t.TextMuted).Grow(1).Shrink(1).MinWidth(0)
		if ui.Button(c, locales.GoalCancel()).Clicked() {
			s.goal, s.focusComposer = nil, x.ID
		}
		if ui.PrimaryButton(c, locales.GoalSet()).Disabled(strings.TrimSpace(e.text) == "").Clicked() {
			s.setGoal(x.ID, e.text)
		}
	})
}

// setGoal hands the goal over. One not taken comes back into its field.
func (s *Shell) setGoal(id, text string) {
	failed := func(err error) {
		var message *workbench.DeliveryError
		if err == nil || errors.As(err, &message) {
			return
		}
		s.sendFailed(err)
		if s.goal == nil && s.wb.Goal(id).Goal == nil {
			s.goal = &goalEdit{session: id, text: text}
		}
	}
	err := s.wb.SetGoalAsync(id, text, func(err error) { s.later(func() { failed(err) }) })
	if err == nil {
		s.goal, s.focusComposer = nil, id
		return
	}
	failed(err)
}

// goalWords says where a goal is.
func goalWords(g workbench.GoalState) string {
	switch {
	case g.Changing:
		return locales.GoalChanging()
	case g.Held:
		return locales.GoalHeld()
	}
	switch g.Goal.Status {
	case agent.GoalActive:
		return locales.GoalActive()
	case agent.GoalWaiting:
		return locales.GoalWaiting()
	case agent.GoalPaused:
		return locales.GoalPaused()
	case agent.GoalBlocked:
		return locales.GoalBlocked()
	case agent.GoalLimited:
		return locales.GoalLimited()
	case agent.GoalReached:
		return locales.GoalReached()
	}
	return locales.GoalUnsaid()
}

// goalNotes are what the Agent found so far, and what the user cannot tell
// from the controls.
func goalNotes(g workbench.GoalState, running bool) []string {
	var out []string
	if g.Goal.Checks > 0 {
		out = append(out, locales.GoalChecks(g.Goal.Checks))
	}
	if g.Goal.Reason != "" {
		out = append(out, locales.GoalReason(oneLine(g.Goal.Reason, 300)))
	}
	if g.Goal.Open() && !g.Support.Pauses {
		if running {
			out = append(out, locales.GoalStopKeeps())
		} else {
			out = append(out, locales.GoalGoesOnNext())
		}
	}
	return out
}

// stop stops the session. With a goal it waits for the Agent to have paused
// it, which the window does not.
func (s *Shell) stop(id string) {
	if !s.wb.Goal(id).Goal.Open() {
		if err := s.wb.Stop(id); err != nil {
			s.notice = s.say(err)
		}
		return
	}
	go func() {
		if err := s.wb.Stop(id); err != nil {
			s.later(func() { s.notice = s.say(err) })
		}
	}()
}
