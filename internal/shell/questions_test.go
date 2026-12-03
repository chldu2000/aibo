package shell_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestQuestionCardSubmitsAndLeavesComposer(t *testing.T) {
	request := agent.ApprovalRequested{
		ID: "ask", ToolID: "never", Action: agent.ActionQuestion,
		Options: []agent.ApprovalOption{{ID: "deny", Kind: agent.Deny, NoNote: true}},
		Questions: []agent.Question{
			{Key: "color", Header: "Color", Text: "Which color?", Other: true, Options: []agent.QuestionOption{
				{Value: "red", Label: "Red"}, {Value: "blue", Label: "Blue", Description: "Like the sea"},
			}},
			{Key: "pets", Header: "Pets", Text: "Which pets?", Other: true, Multi: true, Options: []agent.QuestionOption{
				{Value: "cat", Label: "Cat"}, {Value: "fish", Label: "Fish"},
			}},
		},
	}
	tt, decisions, status := questionTester(t, request)
	if !tt.HasText("Which color?") || !tt.HasText("Like the sea") || tt.HasText(locales.OptionAllowOnce()) || tt.HasText(locales.OptionDenyStop()) {
		t.Fatalf("wrong question card contents: %q", tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; the window shows %q", err, tt.Texts())
		}
	}
	click(locales.QuestionChoiceLabel(1, 1, 1, "Red"))
	click(locales.QuestionChoiceLabel(1, 1, 2, "Blue"))
	click(locales.QuestionChoiceLabel(1, 2, 1, "Cat"))
	click(locales.QuestionChoiceLabel(1, 2, 2, "Fish"))
	click(locales.QuestionOtherLabel(1, 2))
	click(locales.QuestionInputLabel(1, 2))
	tt.Type("Kiwi")
	click(locales.QuestionSubmitLabel(1))
	want := map[string][]string{"color": {"blue"}, "pets": {"cat", "fish", "Kiwi"}}
	checkQuestionDecision(t, decisions, want)
	tt.Frame()
	if !status().Running || tt.HasText("Which color?") || tt.HasText(locales.QuestionAnswered()) {
		t.Errorf("the question should leave the composer while the turn continues: %q", tt.Texts())
	}
}

func questionTester(t *testing.T, request agent.ApprovalRequested) (*ui.Tester, <-chan fake.Decision, func() workbench.Status) {
	t.Helper()
	decisions := make(chan fake.Decision, 1)
	var f *fake.Agent
	f = fake.New(func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		emit(request)
		select {
		case d := <-f.Decisions():
			decisions <- d
		case <-ctx.Done():
			return
		}
		<-ctx.Done()
	})
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	changes := make(chan struct{}, 1024)
	wb.Subscribe(func(workbench.Change) { changes <- struct{}{} })
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "")
	if err := wb.Send(s.ID, "Ask me"); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for wb.Status(s.ID).Approvals == 0 {
		select {
		case <-changes:
		case <-timeout:
			t.Fatal("the question never arrived")
		}
	}
	tt := ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900)
	for range 3 {
		tt.Frame()
		tt.Advance(time.Second)
	}
	return tt, decisions, func() workbench.Status { return wb.Status(s.ID) }
}

func checkQuestionDecision(t *testing.T, decisions <-chan fake.Decision, want map[string][]string) {
	t.Helper()
	select {
	case got := <-decisions:
		if got.ID != "ask" || !reflect.DeepEqual(got.Answers, want) {
			t.Fatalf("decision = %+v, want %v", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answers were not submitted")
	}
}
