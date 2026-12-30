package shell

import (
	"errors"
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// The messages sent but not recorded yet, or that did not go, shown after
// the session's own (workbench.Outbox).

// syncOutbox reads a session's outbox for this frame. A message may have
// been recorded before the change saying so came: the messages are then
// read again, so that it neither vanishes for a frame nor shows twice.
func (s *Shell) syncOutbox(id string, v *sessionView) {
	for {
		box := s.wb.Outbox(id)
		v.outbox = box.Pending
		n := len(v.msgs)
		if !v.loaded || box.Last.Seq == 0 || n > 0 && v.msgs[n-1].Seq >= box.Last.Seq {
			return
		}
		msgs, err := s.wb.Messages(id)
		if err != nil {
			s.notice = s.say(err)
			return
		}
		v.msgs = msgs
		if n := len(msgs); n == 0 || msgs[n-1].Seq < box.Last.Seq {
			return
		}
	}
}

// drafting reports whether the composer of session id holds anything.
func (s *Shell) drafting(id string, v *sessionView) bool {
	return v.draft != "" || v.command != nil || len(v.mentions) > 0 || len(v.attachments) > 0 || v.attaching > 0 || len(s.wb.Drafts(id)) > 0
}

// pendingRow shows the i-th message of the outbox as the user's words
// always show and, when it did not go, why, and what can be done with it.
func (s *Shell) pendingRow(c *ui.Context, x model.Session, v *sessionView, i int, running, gutter bool) {
	t := c.Theme()
	p := v.outbox[i]
	ui.Row(c).Key(p.ID).Gap(10).AlignItems(ui.Start).Padding(4).Children(func() {
		if gutter {
			ui.Box(c).Width(gutterWidth)
		}
		body := ui.Column(c).Key("body").Grow(1).MinWidth(0).MaxWidth(820).Gap(6).AlignItems(ui.End)
		if p.State == workbench.PendingSending {
			// The room it has once recorded, so that nothing moves then.
			body.Padding(0, 0, actionsRoom, 0)
		}
		body.Children(func() {
			s.userWords(c, x, p.Message)
			if p.State == workbench.PendingSending {
				return
			}
			what := locales.NotSent()
			if p.State == workbench.PendingCanceled {
				what = locales.SendCanceled()
			}
			ui.Text(c, what).FontSize(12).Bold().TextColor(t.Warning)
			if p.Err != nil {
				ui.Text(c, s.say(p.Err)).FontSize(12).TextColor(t.Warning).Selectable()
			}
			drafting, n := s.drafting(x.ID, v), fmt.Sprint(i+1)
			ui.Row(c).Gap(6).Children(func() {
				if ui.Button(c, locales.Retry()).Label(locales.RetryPending(n)).Disabled(running).Clicked() && !running {
					s.retryPending(x.ID, p.ID)
				}
				if ui.Button(c, locales.TakeBack()).Label(locales.TakeBackPending(n)).Disabled(drafting).Clicked() && !drafting {
					s.takeBack(x.ID, v, p)
				}
			})
			if drafting {
				ui.Text(c, locales.TakeBackBlocked()).FontSize(11).TextColor(t.TextMuted)
			}
		})
	})
}

// retryPending sends a message of the outbox again. What is wrong with it
// shows on its row.
func (s *Shell) retryPending(id, pendingID string) {
	err := s.wb.RetryPendingAsync(id, pendingID, nil)
	if errors.Is(err, workbench.ErrTurnRunning) || errors.Is(err, workbench.ErrNoSuchPending) {
		s.notice = s.say(err)
	}
}

// takeBack moves a message of the outbox to the composer, which is empty.
func (s *Shell) takeBack(id string, v *sessionView, p workbench.PendingMessage) {
	o, err := s.wb.TakeBack(id, p.ID)
	if err != nil {
		s.notice = s.say(err)
		return
	}
	v.draft, v.mentions, v.attachments = o.Text, o.Mentions, o.Attachments
	if o.Command != "" {
		v.command = &agent.Command{Name: o.Command}
		if p.Message.Command != nil {
			v.command.Description = p.Message.Command.Description
		}
	}
	v.typed, v.caretEnd = v.draft, true
	s.focusComposer = id
}

// userWords shows what a message of the user's carries, and its words.
func (s *Shell) userWords(c *ui.Context, x model.Session, m model.Message) {
	if m.Steered {
		ui.Text(c, locales.Steered()).FontSize(11).TextColor(c.Theme().TextMuted)
	} else if m.Appended {
		ui.Text(c, locales.Appended()).FontSize(11).TextColor(c.Theme().TextMuted)
	}
	for _, id := range m.Refs {
		s.referenceCard(c, id)
	}
	if len(m.Mentions) > 0 {
		ui.Row(c).Gap(6).Wrap().Justify(ui.End).Children(func() {
			for _, f := range m.Mentions {
				s.mentionChip(c, x, f, nil)
			}
		})
	}
	if len(m.Attachments) > 0 {
		s.sentAttachments(c, m)
	}
	switch {
	case m.Command != nil:
		sentCommand(c, m)
	case m.Text != "":
		ui.Text(c, m.Text).Selectable().TextColor(c.Theme().Text).Padding(8, 12).Radius(12).Background(userBubble(c)).MaxWidthPercent(bubbleWidth)
	}
}
