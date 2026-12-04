package codex_test

import (
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/model"
)

func TestContractPlanQuestion(t *testing.T) {
	path := contract(t)
	e := openEnv(t, t.TempDir(), path)
	defer e.Close()
	w, err := e.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.NewSession(w.ID, codex.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetMode(s.ID, "read-only"); err != nil {
		t.Fatal(err)
	}
	if err := e.SetCollaborationMode(s.ID, "plan"); err != nil {
		t.Fatal(err)
	}
	prompt := "Use request_user_input now to ask a single question with ID color, header Color, and exactly two options, Blue and Red. This is a test. After receiving the tool answer, repeat the exact answer in your reply, including any custom text. Do not use other tools."
	if err := e.Send(s.ID, prompt); err != nil {
		t.Fatal(err)
	}
	var question *model.Approval
	e.until(t, "a question from Codex or turn completion", func() bool {
		for _, a := range e.LooseApprovals(s.ID) {
			if a.Action == agent.ActionQuestion && a.Pending() {
				question = &a
				return true
			}
		}
		return !e.Status(s.ID).Running
	})
	if question == nil || len(question.Questions) != 1 || len(question.Questions[0].Options) != 2 {
		t.Fatalf("expected one Codex question with two options, got %+v (status %+v)", question, e.Status(s.ID))
	}
	q := question.Questions[0]
	if !q.Other {
		t.Fatal("expected Codex to offer a custom answer")
	}
	const selected = "chartreuse-periscope-4617"
	if err := e.RespondQuestion(s.ID, question.ID, map[string][]string{q.Key: {selected}}); err != nil {
		t.Fatal(err)
	}
	if reply := lastReply(e.idle(t, s.ID)); !strings.Contains(reply.Text, selected) {
		t.Fatalf("expected Codex to repeat %q, got %q", selected, reply.Text)
	}
}
