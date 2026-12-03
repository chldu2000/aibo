package workbench_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestRespondQuestionPersistsWithToolCall(t *testing.T) {
	for _, tc := range []struct {
		name  string
		loose bool
	}{{"attached", false}, {"loose", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			decision := make(chan fake.Decision, 1)
			request := agent.ApprovalRequested{ID: "ask", ToolID: "tool", Action: agent.ActionQuestion,
				Questions: []agent.Question{{Key: "pets", Text: "Which pets?", Multi: true, Other: true,
					Options: []agent.QuestionOption{{Label: "Cat", Value: "Cat"}}}}}
			var b *bench
			b = open(t, dir, func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
				start := agent.ToolStarted{ToolID: "tool", Name: "AskUserQuestion"}
				if !tc.loose {
					emit(start)
				}
				emit(request)
				select {
				case d := <-b.fake.Decisions():
					decision <- d
				case <-ctx.Done():
					return
				}
				if tc.loose {
					emit(start)
				}
				emit(agent.ToolFinished{ToolID: "tool"})
			})
			defer b.Close()
			_, s := newSession(t, b)
			if err := b.Send(s.ID, "ask about pets"); err != nil {
				t.Fatal(err)
			}
			b.waitFor(t, "the question", func() bool { return b.Status(s.ID).Approvals == 1 })
			if err := b.RespondQuestion(s.ID, request.ID, nil); !errors.Is(err, workbench.ErrQuestionIncomplete) {
				t.Fatalf("submitting without answers: %v", err)
			}
			want := map[string][]string{"pets": {"Cat", "Kiwi"}}
			if err := b.RespondQuestion(s.ID, request.ID, want); err != nil {
				t.Fatal(err)
			}
			b.idle(t, s.ID)
			if got := <-decision; got.ID != request.ID || !reflect.DeepEqual(got.Answers, want) {
				t.Fatalf("forwarded decision = %+v", got)
			}
			check := func(ms []model.Message) {
				t.Helper()
				for _, m := range ms {
					if m.Tool != nil {
						a := m.Tool.Approval
						if a == nil || a.Pending() || a.Expired || !reflect.DeepEqual(a.Questions, request.Questions) ||
							!reflect.DeepEqual(a.QuestionAnswers, want) {
							t.Fatalf("stored approval = %+v", a)
						}
						return
					}
				}
				t.Fatal("missing tool call")
			}
			check(b.messages(t, s.ID))
			if err := b.RespondQuestion(s.ID, request.ID, want); !errors.Is(err, workbench.ErrNoSuchApproval) {
				t.Errorf("submitting twice: %v", err)
			}
			b.Close()
			reopened := open(t, dir, nil)
			defer reopened.Close()
			check(reopened.messages(t, s.ID))
		})
	}
}

// approvalOnlyAgent hides the fake's optional question interface.
type approvalOnlyAgent struct{ agent.Agent }

func (a approvalOnlyAgent) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	s, err := a.Agent.Start(ctx, opts)
	if err != nil {
		return nil, err
	}
	return struct{ agent.Session }{s}, nil
}

func TestRespondQuestionRequiresAgentSupport(t *testing.T) {
	f := fake.New(func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		emit(agent.ApprovalRequested{ID: "ask", Action: agent.ActionQuestion,
			Questions: []agent.Question{{Key: "color", Text: "Which color?", Other: true}}})
		<-ctx.Done()
	})
	w, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{approvalOnlyAgent{f}}})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	b := &bench{Workbench: w, changes: make(chan workbench.Change, 1024)}
	w.Subscribe(func(c workbench.Change) { b.changes <- c })
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "ask about colors"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the question", func() bool { return b.Status(s.ID).Approvals == 1 })
	if err := b.RespondQuestion(s.ID, "ask", map[string][]string{"color": {"Blue"}}); !errors.Is(err, workbench.ErrQuestionUnsupported) {
		t.Fatalf("submitting to an Agent without question support: %v", err)
	}
	if got := b.LooseApprovals(s.ID); len(got) != 1 || !got[0].Pending() {
		t.Fatalf("the unsupported question should remain pending: %+v", got)
	}
}

func TestRespondFormKeepsSecretAnswersOutOfHistory(t *testing.T) {
	dir := t.TempDir()
	decisions := make(chan fake.Decision, 1)
	var b *bench
	b = open(t, dir, func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		emit(agent.ToolStarted{ToolID: "form", Name: "Form"})
		emit(agent.ApprovalRequested{ID: "ask", ToolID: "form", Action: agent.ActionQuestion,
			Questions: []agent.Question{
				{Key: "secret", Secret: true, Field: &agent.QuestionField{Type: agent.QuestionString, Required: true}},
				{Key: "optional", Field: &agent.QuestionField{Type: agent.QuestionInteger, Minimum: "1"}},
			},
		})
		select {
		case d := <-b.fake.Decisions():
			decisions <- d
			emit(agent.ToolFinished{ToolID: "form"})
		case <-ctx.Done():
		}
	})
	defer b.Close()
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "Request a form"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the form", func() bool { return b.Status(s.ID).Approvals == 1 })
	for _, invalid := range []map[string][]string{
		nil, {"secret": {" "}}, {"secret": {"test value"}, "optional": {"0"}},
	} {
		if err := b.RespondQuestion(s.ID, "ask", invalid); !errors.Is(err, workbench.ErrQuestionIncomplete) {
			t.Fatalf("invalid form response: %v", err)
		}
	}
	values := map[string][]string{"secret": {"test value"}}
	if err := b.RespondQuestion(s.ID, "ask", map[string][]string{
		"secret": values["secret"], "undeclared": {"not forwarded"},
	}); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if got := <-decisions; !reflect.DeepEqual(got.Answers, values) {
		t.Fatalf("decision = %+v", got)
	}
	check := func(b *bench) {
		t.Helper()
		for _, m := range b.messages(t, s.ID) {
			if m.Tool != nil && m.Tool.Approval != nil {
				a := m.Tool.Approval
				if a.Pending() || a.Expired || !a.QuestionAnswered || len(a.QuestionAnswers) != 0 {
					t.Fatalf("answered state leaked values or failed to persist: %+v", a)
				}
				return
			}
		}
		t.Fatal("missing form approval")
	}
	check(b)
	b.Close()
	reopened := open(t, dir, nil)
	defer reopened.Close()
	check(reopened)
}
