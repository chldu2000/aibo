package shell

import (
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

type questionCardUI struct {
	number int
	drafts []questionDraft
}

type questionDraft struct {
	single int // 0 is unanswered, options start at 1, and -1 is the user's own answer.
	multi  []bool
	other  bool
	text   string
}

func (d *questionDraft) usesText(q agent.Question) bool {
	return q.Other && (len(q.Options) == 0 || d.single == -1 || d.other)
}

func (d *questionDraft) values(q agent.Question) []string {
	var values []string
	for i, o := range q.Options {
		if d.single == i+1 || d.multi[i] {
			values = append(values, o.Value)
		}
	}
	if d.usesText(q) && strings.TrimSpace(d.text) != "" {
		values = append(values, d.text)
	}
	return values
}

func (s *Shell) questionCard(c *ui.Context, sessionID, key string, a *model.Approval, state *approvalUI) {
	if state.question == nil {
		s.nextQuestionCard++
		st := &questionCardUI{number: s.nextQuestionCard, drafts: make([]questionDraft, len(a.Questions))}
		for i, q := range a.Questions {
			st.drafts[i].multi = make([]bool, len(q.Options))
		}
		state.question = st
	}
	st := state.question
	t := c.Theme()
	ui.Column(c).Key("question-"+a.ID).Label(locales.QuestionCard(st.number)).MinWidth(0).Gap(8).Padding(10, 12).Radius(14).
		Material(glass.Glass{Tint: tinted(c, ui.RGBA(255, 150, 0, 0.22))}).Children(func() {
		ui.Text(c, approvalTitle(a)).Bold().TextColor(t.Text)
		ui.Scroll(c).MaxHeight(380).MinWidth(0).Children(func() {
			ui.Column(c).Gap(12).MinWidth(0).Children(func() {
				for i, q := range a.Questions {
					questionFields(c, st.number, i+1, q, &st.drafts[i])
				}
			})
		})
		answers := make(map[string][]string, len(a.Questions))
		for i, q := range a.Questions {
			if values := st.drafts[i].values(q); len(values) > 0 {
				answers[q.Key] = values
			}
		}
		ui.Row(c).Gap(6).Children(func() {
			finish := func(err error) {
				if err != nil {
					s.notice = s.failed(locales.ApproveFailed, err)
				} else {
					delete(s.approvals, key)
				}
			}
			incomplete := len(answers) == 0 || len(answers) != len(a.Questions)
			if ui.PrimaryButton(c, locales.QuestionSubmit()).Label(locales.QuestionSubmitLabel(st.number)).Disabled(incomplete).Clicked() && !incomplete {
				finish(s.wb.RespondQuestion(sessionID, a.ID, answers))
			}
			for _, o := range a.Options {
				if o.Kind == agent.Deny && ui.Button(c, locales.QuestionDecline()).Label(locales.QuestionDeclineLabel(st.number)).Clicked() {
					finish(s.wb.Approve(sessionID, a.ID, o.ID, ""))
				}
			}
		})
	})
}

func questionFields(c *ui.Context, card, index int, q agent.Question, d *questionDraft) {
	t := c.Theme()
	ui.Column(c).Key(index).Gap(4).MinWidth(0).Children(func() {
		if q.Header != "" {
			ui.Text(c, q.Header).FontSize(11).TextColor(t.TextMuted)
		}
		ui.Text(c, q.Text).Bold()
		ui.RadioGroup(c, func() {
			for i, o := range q.Options {
				label := locales.QuestionChoiceLabel(card, index, i+1, o.Label)
				if q.Multi {
					ui.Checkbox(c, &d.multi[i], o.Label).Label(label)
				} else {
					ui.Radio(c, &d.single, i+1, o.Label).Label(label)
				}
				if o.Description != "" {
					ui.Text(c, o.Description).PaddingStart(24).FontSize(11).TextColor(t.TextMuted)
				}
			}
			if q.Other && len(q.Options) > 0 {
				label := locales.QuestionOtherLabel(card, index)
				if q.Multi {
					ui.Checkbox(c, &d.other, locales.QuestionOther()).Label(label)
				} else {
					ui.Radio(c, &d.single, -1, locales.QuestionOther()).Label(label)
				}
			}
		})
		if d.usesText(q) {
			input := ui.TextInput(c, &d.text).Placeholder(locales.QuestionInput()).Label(locales.QuestionInputLabel(card, index))
			if q.Secret {
				input.Password()
			}
		}
	})
}
