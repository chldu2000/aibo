package shell

import (
	"errors"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// What the composer does with its draft: send it, queue it, or steer: have
// it join the running turn (workbench.SteerMessage). With an Agent that takes
// it in its own time (workbench.Appends), the same is worded as adding a
// message, which promises no more than that.

// sendAction is what a key or a button of the composer does.
type sendAction int

const (
	actNone sendAction = iota
	actSend
	actQueue
	actSteer
)

// sendActions are what Enter, and Ctrl+Enter (⌘Enter on macOS), do with the
// draft of session id. While it cannot be steered, only Enter does anything,
// and queues. The setting swaps the two, but never for a queue paused: the
// user is then to see to it first.
func (s *Shell) sendActions(id string, v *sessionView, running bool) (enter, other sendAction) {
	switch {
	case !s.queues(id, v, running):
		return actSend, actNone
	case !running || s.wb.CanSteer(id, outgoing(v, v.draft)) != nil:
		return actQueue, actNone
	case s.wb.Settings().EnterSteers && s.wb.Queue(id).Paused == workbench.NotPaused:
		return actSteer, actQueue
	}
	return actQueue, actSteer
}

// outgoing is the draft of v, with text for its words.
func outgoing(v *sessionView, text string) workbench.Outgoing {
	o := workbench.Outgoing{Text: text}
	if v != nil {
		o.Mentions, o.Attachments = v.mentions, v.attachments
		if v.command != nil {
			o.Command = v.command.Name
		}
	}
	return o
}

// act does what the composer showed, and says whether the draft went. What
// can no longer be steered stays in the composer, with the reason, rather
// than going another way than the user was told.
func (s *Shell) act(do sendAction, id string, v *sessionView, text string) bool {
	if do != actSteer {
		return s.send(id, text)
	}
	if err := s.wb.SteerMessage(id, outgoing(v, text)); err != nil {
		s.notice = s.sayNotSteered(err, s.wb.Appends(id))
		return false
	}
	v.mentions, v.attachments, v.command = nil, nil, nil
	return true
}

// sayNotSteered words why a message could not be steered, or appended.
func (s *Shell) sayNotSteered(err error, appended bool) string {
	switch {
	case appended && errors.Is(err, workbench.ErrCannotSteer):
		return locales.ErrCannotAppend()
	case appended && errors.Is(err, agent.ErrNoTurnToSteer):
		return locales.ErrNoTurnToAppend()
	}
	return s.say(err)
}

// sendKey handles Enter, and Ctrl+Enter, in the composer of session id, as
// they were last shown to do. bare is set when the draft has nothing besides
// its words. It runs between frames.
func (s *Shell) sendKey(id string, v *sessionView, k ui.TextKey, enter, other sendAction, bare bool) bool {
	if k.Key != ui.KeyEnter || k.Mods != 0 && k.Mods != ui.Cmd {
		return false
	}
	do := enter
	if k.Mods == ui.Cmd {
		if do = other; do == actNone {
			if enter == actSend {
				return false
			}
			// It would steer, but cannot.
			if err := s.wb.CanSteer(id, outgoing(v, k.Text())); err != nil {
				s.notice = s.sayNotSteered(err, s.wb.Appends(id))
			}
			return true
		}
	}
	if v.attaching == 0 && (strings.TrimSpace(k.Text()) != "" || !bare) && s.act(do, id, v, k.Text()) {
		k.SetText("")
	}
	return true
}

// sendButtons shows what the keys do, in words and as buttons: Enter's, and
// before it, the other's. They return what was clicked. appends words
// steering as adding a message.
func (s *Shell) sendButtons(c *ui.Context, enter, other sendAction, appends, empty bool) (clicked sendAction) {
	t := c.Theme()
	hint := ""
	switch {
	case enter == actSteer && appends:
		hint = locales.AppendQueueHint(cmdKey("Enter"))
	case other == actSteer && appends:
		hint = locales.QueueAppendHint(cmdKey("Enter"))
	case enter == actSteer:
		hint = locales.SteerQueueHint(cmdKey("Enter"))
	case other == actSteer:
		hint = locales.QueueSteerHint(cmdKey("Enter"))
	case enter == actQueue:
		hint = locales.QueueHint()
	}
	if hint != "" {
		ui.Text(c, hint).FontSize(11).TextColor(t.TextMuted).MaxLines(1).Shrink(1).MinWidth(0).Padding(0, 6)
	}
	button := func(do sendAction, shortcut string, bg, fg ui.Color) {
		key, symbol, words := "send", "arrow.up", locales.Send()
		switch do {
		case actNone:
			return
		case actQueue:
			symbol, words = "plus", locales.QueueWith(shortcut)
		case actSteer:
			// Of its own, so that a click never does what was not shown.
			key, symbol, words = "steer", "arrow.turn.down.right", locales.SteerWith(shortcut)
			if appends {
				words = locales.AppendWith(shortcut)
			}
		}
		if empty {
			bg = t.Border
		}
		if roundButton(c.Key(key), symbol, words, bg, fg).Margin(0, 0, 0, 6).Clicked() && !empty {
			clicked = do
		}
	}
	button(other, cmdKey("Enter"), t.SurfaceHover, t.Text)
	button(enter, "Enter", t.Accent, t.AccentText)
	return clicked
}

// steeredState says what became of a message of the queue meant to join a
// turn, or to be appended.
func steeredState(c *ui.Context, state model.QueuedState, appended bool) {
	t := c.Theme()
	sending, not := locales.QueueSteering(), locales.QueueNotSteered()
	if appended {
		sending, not = locales.QueueAppending(), locales.QueueNotAppended()
	}
	switch state {
	case model.QueuedSteering:
		ui.Text(c, sending).FontSize(11).TextColor(t.TextMuted)
	case model.QueuedNotSteered:
		ui.Text(c, not).FontSize(11).TextColor(t.Warning)
	case model.QueuedUnknown:
		ui.Text(c, locales.QueueSteerUnknown()).FontSize(11).TextColor(t.Warning)
	}
}

// steerControls are what steering offers for a message of the queue, named
// no: to have it join the turn, and, when it did not, to wait for its own.
func (s *Shell) steerControls(c *ui.Context, x model.Session, m workbench.QueuedMessage, no string) {
	held := m.State != model.QueuedWaiting
	if s.wb.CanSteerQueued(x.ID, m.ID) == nil {
		first, again := locales.QueueSteer(no), locales.QueueSteerAgain(no)
		if s.wb.Appends(x.ID) {
			first, again = locales.QueueAppend(no), locales.QueueAppendAgain(no)
		}
		words := first
		if held {
			words = again
		}
		if iconButton(c, "arrow.turn.down.right", words).Clicked() {
			s.queueDone(s.wb.SteerQueued(x.ID, m.ID, m.Version))
		}
	}
	if held && iconButton(c, "plus", locales.QueueInstead(no)).Clicked() {
		s.queueDone(s.wb.QueueSteered(x.ID, m.ID, m.Version))
	}
}

// resends says what sending the last turn's message again repeats, "" when
// that is just the last message: what was steered into the turn, or appended,
// is not.
func resends(msgs []model.Message) string {
	steered := false
	for i := len(msgs) - 1; i >= 0; i-- {
		switch m := msgs[i]; {
		case m.Kind != model.UserMessage:
		case m.Steered, m.Appended:
			steered = true
		case steered:
			words := oneLine(m.Text, 60)
			if words == "" {
				words = locales.QueueNoText()
			}
			return locales.RetryResends(words)
		default:
			return ""
		}
	}
	return ""
}
