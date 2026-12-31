package shell

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// The queue above the composer: the messages waiting for their turns, and
// what can be done with them (workbench.Queue).

// queueUI is what the window does with the queues.
type queueUI struct {
	// edits are the messages being edited, one a session at most, by session;
	// clear the clearing waiting for a second click.
	edits map[string]*queueEdit
	clear *queueClear
}

// queueEdit is a queued message being edited, apart from the composer's
// draft. The queue does not send it meanwhile.
type queueEdit struct {
	session, id string
	version     int
	text        string
	mentions    []model.Mention
	attachments []model.Attachment
	refs        []string
}

// queueClear is a queue to be cleared, once confirmed, as it was at
// revision; send then sends the composer's command, which needs that, and
// recover, when set, recovers the native session so, which does too.
type queueClear struct {
	session  string
	revision int
	send     bool
	recover  *workbench.Recovery
}

// queues reports whether what the composer holds is queued rather than
// sent: while a turn runs, or others wait. A command never waits behind
// them.
func (s *Shell) queues(id string, v *sessionView, running bool) bool {
	return running || v.command == nil && len(s.wb.Queue(id).Items) > 0
}

// queuePanel shows the queue of session x, if it has one.
func (s *Shell) queuePanel(c *ui.Context, x model.Session) {
	q := s.wb.Queue(x.ID)
	// One on its way shows among the messages (pendingRow).
	items := slices.DeleteFunc(q.Items, func(m workbench.QueuedMessage) bool { return m.Sending })
	edit := s.queue.edits[x.ID]
	if len(items) == 0 {
		if s.queue.clear != nil && s.queue.clear.session == x.ID {
			s.queue.clear = nil
		}
		if edit == nil {
			return
		}
	}
	t := c.Theme()
	ui.Column(c).Key("queue").Gap(6).Padding(8, 12).Radius(14).Material(glass.Glass{}).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.QueueCount(len(items))).FontSize(12).Bold().TextColor(t.Text).NoWrap()
			ui.Text(c, pausedWords(q.Paused)).FontSize(12).TextColor(t.Warning).Grow(1).Shrink(1).MinWidth(0)
			if q.Paused != workbench.NotPaused {
				if ui.Button(c, locales.QueueResume()).Clicked() {
					s.queueDone(s.wb.ResumeQueue(x.ID))
				}
			} else if ui.Button(c, locales.QueuePause()).Clicked() {
				s.queueDone(s.wb.PauseQueue(x.ID))
			}
			if ui.Button(c, locales.QueueClear()).Clicked() {
				s.queue.clear = &queueClear{session: x.ID, revision: q.Revision}
			}
		})
		if clear := s.queue.clear; clear != nil && clear.session == x.ID {
			s.confirmClear(c, clear)
		}
		ui.Scroll(c).MaxHeight(220).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				shown := false
				for i, m := range items {
					if edit != nil && edit.id == m.ID {
						shown = true
						s.queueEditor(c, x, edit)
						continue
					}
					s.queueRow(c, x, m, i, len(items))
				}
				if edit != nil && !shown {
					// Removed in another window: its words are still here.
					s.queueEditor(c, x, edit)
				}
			})
		})
		ui.Text(c, locales.QueueUses(s.modelName(x), s.modeOf(x).Name)).FontSize(11).TextColor(t.TextMuted)
	})
}

// modelName is the model session x uses, as far as known.
func (s *Shell) modelName(x model.Session) string {
	var list []agent.Model
	if s.wb.TellsModels(x.Agent) {
		list = s.modelsOf(x.Agent, workbench.PeekModels).Models
	}
	return modelInUse(x, s.wb.Status(x.ID), list).name
}

// queueRow shows the i-th of n queued messages.
func (s *Shell) queueRow(c *ui.Context, x model.Session, m workbench.QueuedMessage, i, n int) {
	t := c.Theme()
	no := fmt.Sprint(i + 1)
	ui.Row(c).Key(m.ID).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, no).FontSize(11).TextColor(t.TextMuted).NoWrap()
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			words := oneLine(m.Text, 200)
			if words == "" {
				words = locales.QueueNoText()
			}
			ui.Text(c, words).FontSize(13).TextColor(t.Text).MaxLines(1)
			if with := s.carried(x, m.Queued); len(with) > 0 {
				ui.Text(c, strings.Join(with, " · ")).FontSize(11).TextColor(t.TextMuted).MaxLines(1)
			}
			steeredState(c, m.State, m.Appended)
			if m.Err != nil && m.State != model.QueuedUnknown {
				ui.Text(c, s.sayNotSteered(m.Err, m.Appended)).FontSize(11).TextColor(t.Warning).Selectable()
			}
			if m.Editing {
				ui.Text(c, locales.QueueEditing()).FontSize(11).TextColor(t.TextMuted)
			}
		})
		if m.State == model.QueuedSteering {
			return
		}
		s.steerControls(c, x, m, no)
		if i > 0 && iconButton(c, "chevron.up", locales.QueueUp(no)).Clicked() {
			s.queueDone(s.wb.MoveQueued(x.ID, m.ID, m.Version, true))
		}
		if i < n-1 && iconButton(c, "chevron.down", locales.QueueDown(no)).Clicked() {
			s.queueDone(s.wb.MoveQueued(x.ID, m.ID, m.Version, false))
		}
		// One at a time, so that what was typed is not lost.
		if s.queue.edits[x.ID] == nil && iconButton(c, "pencil", locales.QueueEdit(no)).Clicked() {
			s.editQueued(x.ID, m.ID)
		}
		if iconButton(c, "trash", locales.QueueRemove(no)).Clicked() {
			s.queueDone(s.wb.RemoveQueued(x.ID, m.ID, m.Version))
		}
	})
}

// carried names what a queued message carries besides its words.
func (s *Shell) carried(x model.Session, m model.Queued) []string {
	var out []string
	for _, id := range m.Refs {
		if r, ok := s.wb.Reference(id); ok {
			out = append(out, s.refLabel(r))
		}
	}
	for _, f := range m.Mentions {
		out = append(out, s.mentionName(x, f))
	}
	for _, a := range m.Attachments {
		out = append(out, a.Name)
	}
	return out
}

// editQueued opens a queued message for editing. It is held first, then
// read as it is.
func (s *Shell) editQueued(id, queuedID string) {
	s.wb.EditingQueued(s.editor(id), id, queuedID)
	for _, m := range s.wb.Queue(id).Items {
		if m.ID == queuedID && !m.Sending && m.State != model.QueuedSteering {
			if s.queue.edits == nil {
				s.queue.edits = map[string]*queueEdit{}
			}
			s.queue.edits[id] = &queueEdit{session: id, id: queuedID, version: m.Version, text: m.Text, mentions: m.Mentions, attachments: m.Attachments, refs: m.Refs}
			return
		}
	}
	s.endEdit(id)
	s.notice = s.say(workbench.ErrNoSuchQueued)
}

// editor names this window's editor of session id's queue.
func (s *Shell) editor(id string) string { return s.viewer + "/" + id }

// endEdit closes the editor of a session's queue, and lets the queue go on.
func (s *Shell) endEdit(id string) {
	delete(s.queue.edits, id)
	s.wb.EditingQueued(s.editor(id), "", "")
}

// endEdits closes every editor, as the window closes.
func (s *Shell) endEdits() {
	for id := range s.queue.edits {
		s.endEdit(id)
	}
}

// queueEditor edits a queued message in its place in the list.
func (s *Shell) queueEditor(c *ui.Context, x model.Session, e *queueEdit) {
	t := c.Theme()
	ui.Column(c).Key("edit" + e.id).Gap(6).Padding(6).Radius(8).BorderWidth(1).BorderColor(t.Accent).Children(func() {
		ui.TextArea(c, &e.text).Label(locales.QueueEditField()).MinHeight(44).MaxHeight(140)
		if len(e.refs)+len(e.mentions)+len(e.attachments) > 0 {
			ui.Row(c).Gap(6).Wrap().Children(func() {
				for i, id := range e.refs {
					r, _ := s.wb.Reference(id)
					if queueChip(c, id, "paperclip", s.refLabel(r)) {
						e.refs = slices.Delete(slices.Clone(e.refs), i, i+1)
						break
					}
				}
				for i, f := range e.mentions {
					if queueChip(c, "m"+f.Path, "doc.text", s.mentionName(x, f)) {
						e.mentions = slices.Delete(slices.Clone(e.mentions), i, i+1)
						break
					}
				}
				for i, a := range e.attachments {
					if queueChip(c, "a"+a.File, "photo", a.Name) {
						e.attachments = slices.Delete(slices.Clone(e.attachments), i, i+1)
						break
					}
				}
			})
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.QueueEditing()).FontSize(11).TextColor(t.TextMuted).Grow(1).Shrink(1).MinWidth(0)
			if ui.Button(c, locales.QueueCancelEdit()).Clicked() {
				s.endEdit(e.session)
			}
			if ui.PrimaryButton(c, locales.QueueSave()).Clicked() {
				s.saveEdit(e)
			}
		})
	})
}

// queueChip shows something a message being edited carries, and reports a
// click on taking it out.
func queueChip(c *ui.Context, key, symbol, name string) (remove bool) {
	t := c.Theme()
	ui.Row(c).Key(key).Gap(6).Padding(3, 4, 3, 8).Radius(8).AlignItems(ui.Center).BorderWidth(1).BorderColor(t.Border).Children(func() {
		icon(c, symbol).Size(12).Color(t.TextMuted)
		ui.Text(c, name).FontSize(12).TextColor(t.Text).MaxLines(1).TruncateMiddle().MaxWidth(280)
		remove = iconButton(c, "xmark", locales.QueueDrop(name)).Clicked()
	})
	return remove
}

// saveEdit saves the message being edited. What was typed stays when it
// cannot be; when another window changed the message, saving again replaces
// that.
func (s *Shell) saveEdit(e *queueEdit) {
	o := workbench.Outgoing{Text: e.text, Mentions: e.mentions, Attachments: e.attachments}
	err := s.wb.EditQueued(e.session, e.id, e.version, o, e.refs)
	if err == nil {
		s.endEdit(e.session)
		return
	}
	s.notice = s.say(err)
	if errors.Is(err, workbench.ErrQueueChanged) {
		for _, m := range s.wb.Queue(e.session).Items {
			if m.ID == e.id {
				e.version = m.Version
			}
		}
	}
}

// confirmClear asks before clearing the queue.
func (s *Shell) confirmClear(c *ui.Context, q *queueClear) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		text := locales.QueueClearConfirm()
		switch {
		case q.send:
			text = locales.QueueClearReset()
		case q.recover != nil:
			text = locales.QueueClearRecover()
		}
		ui.Text(c, text).FontSize(12).TextColor(t.Text).Grow(1).Shrink(1).MinWidth(0)
		if ui.Button(c, locales.QueueKeep()).Clicked() {
			s.queue.clear = nil
		}
		if ui.Button(c, locales.QueueClearDo()).TextColor(t.Danger).Clicked() {
			s.queue.clear = nil
			if err := s.wb.ClearQueue(q.session, q.revision); err != nil {
				s.notice = s.say(err)
				return
			}
			s.endEdit(q.session)
			if q.recover != nil {
				s.recoverNative(q.session, *q.recover)
			}
			if v := s.views[q.session]; q.send && v != nil && s.send(q.session, v.draft) {
				v.draft = ""
			}
		}
	})
}

// queueDone says why an operation on the queue failed, if it did.
func (s *Shell) queueDone(err error) {
	if err != nil {
		s.notice = s.say(err)
	}
}

// pausedWords says why a queue is paused, "" when it is not.
func pausedWords(why workbench.QueuePause) string {
	switch why {
	case workbench.NotPaused:
		return ""
	case workbench.PausedStopped:
		return locales.QueuePausedStopped()
	case workbench.PausedLimited:
		return locales.QueuePausedLimited()
	case workbench.PausedRefused:
		return locales.QueuePausedRefused()
	case workbench.PausedFailed:
		return locales.QueuePausedFailed()
	case workbench.PausedUnknown:
		return locales.QueuePausedUnknown()
	case workbench.PausedItem:
		return locales.QueuePausedItem()
	case workbench.PausedRestart:
		return locales.QueuePausedRestart()
	case workbench.PausedReset:
		return locales.QueuePausedReset()
	case workbench.PausedAgent:
		return locales.QueuePausedAgent()
	case workbench.PausedRollback:
		return locales.QueuePausedRollback()
	case workbench.PausedGoal:
		return locales.QueuePausedGoal()
	}
	return locales.QueuePausedUser()
}

// undelivered says, under the session's last message when it is the
// user's, that the Agent did not get it, or may not have, and offers to
// send it again: only the user can tell whether that repeats anything.
func (s *Shell) undelivered(c *ui.Context, x model.Session, m model.Message) {
	what := locales.NotDelivered()
	switch m.Delivery {
	case model.DeliveryFailed:
	case model.DeliveryUnknown:
		what = locales.DeliveryUnknown()
	default:
		return
	}
	ui.Text(c, what).FontSize(12).TextColor(c.Theme().Warning)
	if ui.Button(c, locales.ResendMessage()).Clicked() {
		tell := func(err error) {
			if err != nil && !errors.Is(err, agents.ErrNotLoggedIn) {
				s.notice = s.say(err)
			}
		}
		if err := s.wb.RetryAsync(x.ID, func(err error) { s.later(func() { tell(err) }) }); err != nil {
			tell(err)
		}
	}
}
