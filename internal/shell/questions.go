package shell

import (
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

func (s *Shell) questionCard(c *ui.Context, sessionID, key string, a *model.Approval, state *approvalUI) {
	if state.question == nil {
		s.nextQuestionCard++
		st := &questionCardUI{number: s.nextQuestionCard, drafts: make([]questionDraft, len(a.Questions))}
		for i, q := range a.Questions {
			st.drafts[i] = newQuestionDraft(q)
		}
		state.question = st
	}
	st := state.question
	t := c.Theme()
	ui.Column(c).Key("question-"+a.ID).Label(locales.QuestionCard(st.number)).MinWidth(0).Gap(8).Padding(10, 12).Radius(14).
		Material(glass.Glass{Tint: tinted(c, ui.RGBA(255, 150, 0, 0.22))}).Children(func() {
		session, _ := s.wb.Session(sessionID)
		ui.Text(c, locales.QuestionFrom(s.agentName(session.Agent))).Bold().TextColor(t.Text)
		if a.Tool != "" && a.Reason != "" {
			ui.Text(c, a.Tool).FontSize(11).TextColor(t.TextMuted)
		}
		if a.Reason != "" {
			ui.Text(c, a.Reason)
		}
		answers := make(map[string][]string, len(a.Questions))
		incomplete := false
		ui.Scroll(c).MaxHeight(380).MinWidth(0).Children(func() {
			ui.Column(c).Gap(12).MinWidth(0).Children(func() {
				for i, q := range a.Questions {
					if !questionFields(c, st.number, i+1, q, &st.drafts[i], answers) {
						incomplete = true
					}
				}
			})
		})
		ui.Row(c).Gap(6).Children(func() {
			finish := func(err error) {
				if err != nil {
					s.notice = s.failed(locales.ApproveFailed, err)
				} else {
					delete(s.approvals, key)
				}
			}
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
