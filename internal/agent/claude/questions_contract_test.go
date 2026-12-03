package claude_test

import (
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/model"
)

func TestContractAskUserQuestion(t *testing.T) {
	e := openEnv(t, t.TempDir(), contract(t))
	defer e.Close()
	w, err := e.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.NewSession(w.ID, claude.Kind, contractModel)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Send(s.ID, "Use AskUserQuestion to ask which color I prefer, Red or Blue. Wait for my answer and then repeat it."); err != nil {
		t.Fatal(err)
	}
	var a *model.Approval
	e.until(t, "Claude to ask a question or end the turn", func() bool {
		for _, p := range e.LooseApprovals(s.ID) {
			if p.Pending() && p.Action == agent.ActionQuestion {
				a = &p
				return true
			}
		}
		ms, _ := e.Messages(s.ID)
		for _, m := range ms {
			if m.Tool != nil && m.Tool.Approval.Pending() && m.Tool.Approval.Action == agent.ActionQuestion {
				a = m.Tool.Approval
				return true
			}
		}
		return !e.Status(s.ID).Running
	})
	if a == nil || len(a.Questions) != 1 {
		t.Fatalf("expected one question, got %+v; status: %+v", a, e.Status(s.ID))
	}
	if err := e.RespondQuestion(s.ID, a.ID, map[string][]string{a.Questions[0].Key: {"Moss green"}}); err != nil {
		t.Fatal(err)
	}
	e.until(t, "the turn to end", func() bool { return !e.Status(s.ID).Running })
	ms, _ := e.Messages(s.ID)
	for _, m := range ms {
		if m.Kind == model.AgentReply && strings.Contains(strings.ToLower(m.Text), "moss green") {
			return
		}
	}
	t.Fatalf("Claude did not repeat the answer; status: %+v, messages: %+v", e.Status(s.ID), ms)
}
