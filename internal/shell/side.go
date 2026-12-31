package shell

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// The details' page of side conversations (workbench.AskSide): questions
// about the open session, asked beside it while it goes on. The page shows
// one of them, or the form that asks a new one, which says before anything
// is sent who gets which messages.

// sidePage is the page's name.
const sidePage = "side"

// aside is what the page keeps of a session.
type aside struct {
	// asking shows the form, about the messages from..to, or all when zero.
	asking   bool
	from, to int
	// agent is who is asked; "" for the session's own, if it can be.
	agent agent.Kind
	draft string
	// shown is the side conversation that shows, else the last.
	shown string
}

func (s *Shell) aside(id string) *aside {
	a := s.asides[id]
	if a == nil {
		if s.asides == nil {
			s.asides = map[string]*aside{}
		}
		a = &aside{}
		s.asides[id] = a
	}
	return a
}

// openAside opens the form for a question about messages from..to of the
// open session, all when zero.
func (s *Shell) openAside(id string, from, to int) {
	a := s.aside(id)
	a.asking, a.from, a.to = true, from, to
	s.detail.open = true
	s.showPage(sidePage)
}

// showSide shows a side conversation beside its session, messages from..to
// highlighted (none when zero).
func (s *Shell) showSide(x model.Session, from, to int) {
	id := x.Origin.SessionID
	if s.current != id {
		s.selectSession(id)
	}
	a := s.aside(id)
	a.asking, a.shown = false, x.ID
	s.detail.open = true
	s.showPage(sidePage)
	v := s.view(x.ID)
	v.highlight = [2]int{from, to}
	if i := slices.IndexFunc(v.msgs, func(m model.Message) bool { return m.Seq == from }); i >= 0 {
		v.list.FollowEnd = false
		v.list.ScrollTo(i, ui.Start)
	}
}

// endedWithin is the first and last of the messages from..to, all when
// zero, that have ended, as a reference holds them, and how many they are.
func endedWithin(msgs []model.Message, from, to int) (first, last, n int) {
	for _, m := range msgs {
		if !m.State.Ended() || to > 0 && m.Seq > to {
			break
		}
		if m.Seq < from {
			continue
		}
		if n == 0 {
			first = m.Seq
		}
		last = m.Seq
		n++
	}
	return first, last, n
}

// sides is the page of session x.
func (s *Shell) sides(c *ui.Context, x model.Session) {
	a, all := s.aside(x.ID), s.wb.Sides(x.ID)
	if a.asking || len(all) == 0 {
		ui.Scroll(c).Key("ask").Grow(1).MinHeight(0).Children(func() {
			s.askForm(c, x, a, len(all) > 0)
		})
		return
	}
	at := slices.IndexFunc(all, func(y model.Session) bool { return y.ID == a.shown })
	if at < 0 {
		at = len(all) - 1
	}
	t := c.Theme()
	ui.Row(c).Key("sides").Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		for i, y := range all {
			label := locales.SideNumber(fmt.Sprint(i+1), sessionTitle(y))
			chip := ui.Row(c).Key(y.ID).Gap(5).Padding(4, 8).Radius(8).AlignItems(ui.Center).MaxWidth(180).Label(label).Tooltip(label).Children(func() {
				s.agentGlyph(c, y.Agent, 14)
				ui.Text(c, sessionTitle(y)).FontSize(12).TextColor(t.Text).MaxLines(1).Shrink(1).MinWidth(0)
				if s.wb.Status(y.ID).Running {
					ui.Spinner(c).FontSize(10).Label(locales.Running())
				}
			})
			if i == at {
				chip.Background(raised(c))
			} else if chip.Hovered() {
				chip.Background(veil(c, 0.08))
			}
			if chip.Clicked() {
				a.shown = y.ID
			}
		}
		if iconButton(c, "plus", locales.SideNew()).Clicked() {
			a.asking, a.from, a.to = true, 0, 0
		}
	})
	s.sideChat(c, x, all[at])
}

// askForm asks a new question: of whom, about which messages.
func (s *Shell) askForm(c *ui.Context, x model.Session, a *aside, others bool) {
	t := c.Theme()
	note := func(text string, ink ui.Color) { ui.Text(c, text).FontSize(12).TextColor(ink) }
	ui.Column(c).Gap(10).Padding(0, 4).Children(func() {
		note(locales.SideExplain(), t.TextMuted)
		able := s.wb.SideAgents()
		if len(able) == 0 {
			note(locales.SideNone(), t.Warning)
			return
		}
		kinds := func(k agent.Kind) bool {
			return slices.ContainsFunc(able, func(i workbench.AgentInfo) bool { return i.Kind == k })
		}
		if !kinds(a.agent) {
			if a.agent = x.Agent; !kinds(x.Agent) {
				a.agent = able[0].Kind
			}
		}
		var names []string
		byName := map[string]agent.Kind{}
		chosen := ""
		for _, i := range able {
			name := i.Name
			if _, taken := byName[name]; taken {
				name += " (" + string(i.Kind) + ")"
			}
			names, byName[name] = append(names, name), i.Kind
			if i.Kind == a.agent {
				chosen = name
			}
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			note(locales.SideAgent(), t.TextMuted)
			if ui.Select(c, &chosen, names).Label(locales.SideAgent()).Changed() {
				a.agent = byName[chosen]
			}
		})
		if !kinds(x.Agent) {
			note(locales.SideOwnCannot(s.agentName(x.Agent)), t.TextMuted)
		}
		first, last, n := endedWithin(s.view(x.ID).msgs, a.from, a.to)
		if n == 0 {
			note(locales.ErrNothingToRef(), t.Warning)
		} else {
			ui.Column(c).Gap(4).Padding(8, 10).Radius(10).Background(veil(c, 0.035)).Children(func() {
				note(locales.SideReceives(chosen, refs.Range(first, last), n), t.Text)
				note(locales.SideCutoff(fmt.Sprint(last)), t.TextMuted)
				if a.to > 0 && ui.Button(c, locales.SideWhole()).Clicked() {
					a.from, a.to = 0, 0
				}
			})
		}
		ask := func(text string) bool {
			return n > 0 && strings.TrimSpace(text) != "" && s.askAside(x, a, first, last, text)
		}
		input := ui.TextArea(c, &a.draft).Label(locales.SideQuestion()).Placeholder(locales.SideQuestion()).MinHeight(70).MaxHeight(draftMaxHeight(c)).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				if ask(k.Text()) {
					k.SetText("")
				}
				return true
			})
		if a.asking {
			input.AutoFocus()
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			if others && ui.Button(c, locales.Cancel()).Label(locales.SideCancel()).Clicked() {
				a.asking = false
			}
			empty := n == 0 || strings.TrimSpace(a.draft) == ""
			if ui.PrimaryButton(c, locales.SideAsk()).Disabled(empty).Clicked() && ask(a.draft) {
				a.draft = ""
			}
		})
	})
}

// askAside opens the side conversation with its first question, and says
// whether it did. A question that could not be sent is in its composer.
func (s *Shell) askAside(x model.Session, a *aside, from, to int, text string) bool {
	y, err := s.wb.AskSide(x.ID, from, to, a.agent)
	if err != nil {
		s.notice = s.failed(locales.SideFailed, err)
		return false
	}
	a.asking, a.from, a.to, a.shown = false, 0, 0, y.ID
	v := s.view(y.ID)
	if !s.send(y.ID, text) {
		v.draft, v.typed = text, text
	}
	s.focusComposer = y.ID
	return true
}

// sideChat is the side conversation y about session x: what it knows of
// it, its messages, what can be done with it, and its composer.
func (s *Shell) sideChat(c *ui.Context, x, y model.Session) {
	t := c.Theme()
	v, st := s.view(y.ID), s.wb.Status(y.ID)
	// Its calls are not in the details, which are of the session beside.
	v.aside = true
	ui.Text(c, locales.SideScope(s.agentName(y.Agent), fmt.Sprint(y.Origin.Seq))).Key("scope").FontSize(11).TextColor(t.TextMuted).Padding(0, 4)
	s.syncOutbox(y.ID, v)
	v.rows = len(v.msgs)
	n := v.rows + len(v.outbox)
	if st.Running {
		n++
	}
	ui.List(c.Key("side"+y.ID), &v.list, n, func(i int) {
		switch {
		case i < v.rows:
			s.sideMessage(c, y, v, v.msgs[i], !st.Running && i == v.rows-1)
		case i-v.rows < len(v.outbox):
			s.pendingRow(c, y, v, i-v.rows, st.Running, false)
		default:
			s.working(c, y, st, 4)
		}
	}).Grow(1).MinHeight(0).Gap(8)
	if st.ResumeFailed != nil {
		s.resumeBanner(c, y.ID, st)
	}
	s.loginBanner(c, y, st)
	var failure *workbench.Failure
	if errors.As(st.Error, &failure) {
		ui.Text(c, s.sayFailure(s.agentName(y.Agent), failure)).Key("failure").FontSize(12).TextColor(t.Warning).Selectable().Padding(0, 4)
	}
	ui.Row(c).Key("side-actions").Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		_, last, _ := endedWithin(v.msgs, 0, 0)
		// One that can only be read has no composer to take it.
		answered := !readOnlyImport(x) && slices.ContainsFunc(v.msgs, func(m model.Message) bool { return m.Kind == model.AgentReply && m.State.Ended() })
		given := slices.ContainsFunc(s.wb.Drafts(x.ID), func(r model.Reference) bool { return r.SourceID == y.ID && r.To == last })
		back := locales.SideReferenceBack()
		if given {
			back = locales.SideReferenced()
		}
		if ui.Button(c, back).Tooltip(locales.SideReferenceBackNote()).Disabled(!answered || given).Clicked() && answered && !given {
			if _, err := s.wb.ReferenceSession(y.ID, x.ID); err != nil {
				s.notice = s.failed(locales.ReferenceFailed, err)
			} else {
				s.focusComposer = x.ID
			}
		}
		if ui.Button(c, locales.SideSave()).Tooltip(locales.SideSaveNote()).Clicked() {
			if err := s.wb.SaveSide(y.ID); err != nil {
				s.notice = s.say(err)
			} else {
				v.aside = false
				s.goTo(y.ID, 0, 0)
			}
		}
		if ui.Button(c, locales.SideDiscard()).Tooltip(locales.SideDiscardNote()).Clicked() {
			if err := s.wb.DiscardSide(y.ID); err != nil {
				s.notice = s.say(err)
			} else {
				delete(s.views, y.ID)
			}
		}
	})
	s.sideComposer(c, y, v, st)
}

// sideMessage is a message of a side conversation.
func (s *Shell) sideMessage(c *ui.Context, y model.Session, v *sessionView, m model.Message, last bool) {
	row := ui.Column(c).Gap(6).Padding(4).Radius(10)
	if m.Kind == model.UserMessage {
		row.AlignItems(ui.End)
	}
	row.Children(func() {
		switch m.Kind {
		case model.UserMessage:
			s.userWords(c, y, m)
			if last && !s.signedOut(y, s.wb.Status(y.ID)) {
				s.undelivered(c, y, m)
			}
		case model.ToolCall:
			s.tool(c, v, fmt.Sprint(m.Seq), fmt.Sprint(m.Seq), m)
		case model.Plan:
			plan(c, m)
		default:
			s.reply(c, v, m)
		}
		if m.State == model.Interrupted && m.Kind != model.ToolCall {
			ui.Text(c, locales.Interrupted()).FontSize(11).TextColor(c.Theme().TextMuted)
		}
	})
	if v.highlight[0] > 0 && m.Seq >= v.highlight[0] && m.Seq <= v.highlight[1] {
		row.Background(tinted(c, ui.RGBA(40, 120, 255, 0.16)))
	}
}

// sideComposer asks on. A question waits in it while the last is answered:
// a side conversation has no queue.
func (s *Shell) sideComposer(c *ui.Context, y model.Session, v *sessionView, st workbench.Status) {
	t := c.Theme()
	blocked := st.ResumeFailed != nil
	sendable := func(text string) bool {
		return !st.Running && !blocked && strings.TrimSpace(text) != ""
	}
	ui.Row(c).Key("side-composer").Gap(6).Padding(6, 10).Radius(12).AlignItems(ui.End).Background(veil(c, 0.05)).Children(func() {
		prompt := locales.SideFollowUp(s.agentName(y.Agent))
		input := ui.TextAreaBase(c.Key("draft"+y.ID), &v.draft).Label(prompt).Placeholder(prompt).Grow(1).MinWidth(0).MinHeight(30).MaxHeight(draftMaxHeight(c) / 2).Disabled(blocked).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				if sendable(k.Text()) && s.send(y.ID, k.Text()) {
					k.SetText("")
				}
				return true
			})
		if s.focusComposer == y.ID {
			input.Focus()
			s.focusComposer = ""
		}
		if st.Running {
			if roundButton(c, "stop.fill", locales.SideStop(), t.Text, t.Background).Clicked() {
				if err := s.wb.Stop(y.ID); err != nil {
					s.notice = s.say(err)
				}
			}
			return
		}
		bg := t.Accent
		if !sendable(v.draft) {
			bg = t.Border
		}
		if roundButton(c, "arrow.up", locales.SideSend(), bg, t.AccentText).Clicked() && sendable(v.draft) && s.send(y.ID, v.draft) {
			v.draft = ""
		}
	})
}
