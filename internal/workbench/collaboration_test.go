package workbench_test

import (
	"context"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/workbench"
)

type collaborationAgent struct{ *fake.Agent }

func (collaborationAgent) CollaborationModes(context.Context) ([]agent.CollaborationMode, error) {
	return []agent.CollaborationMode{{ID: "plan", Name: "Plan"}, {ID: "default", Name: "Default", Default: true}}, nil
}

func TestCollaborationModeTurnAndPersistence(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	openBench := func() *bench {
		t.Helper()
		f := fake.New(sc.respond)
		b, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{collaborationAgent{f}}})
		if err != nil {
			t.Fatal(err)
		}
		env := &bench{Workbench: b, fake: f, changes: make(chan workbench.Change, 1024)}
		b.Subscribe(func(c workbench.Change) { env.changes <- c })
		t.Cleanup(func() { b.Close() })
		return env
	}
	b := openBench()
	_, s := newSession(t, b)
	if err := b.SetCollaborationMode(s.ID, "missing"); !errors.Is(err, workbench.ErrNoSuchCollaborationMode) {
		t.Fatalf("unknown preset: %v", err)
	}
	if err := b.SetCollaborationMode(s.ID, "plan"); err != nil {
		t.Fatal(err)
	}
	b.Close()
	b = openBench()
	if stored, _ := b.Session(s.ID); stored.CollaborationMode != "plan" || stored.Mode != s.Mode {
		t.Fatalf("after reopen: %+v", stored)
	}
	if err := b.Send(s.ID, "Plan a feature"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.CollaborationModeReported{ID: "default", Resumed: true})
	b.waitFor(t, "the resume report", func() bool { return b.Status(s.ID).CollaborationMode == "default" })
	if selected, _ := b.Session(s.ID); selected.CollaborationMode != "plan" {
		t.Fatalf("resume changed the pending selection to %q", selected.CollaborationMode)
	}
	if err := b.SetCollaborationMode(s.ID, "default"); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Fatalf("switch during a turn: %v", err)
	}
	sc.emit(agent.CollaborationModeReported{ID: "plan"})
	sc.emit(agent.ApprovalRequested{ID: "question", Action: agent.ActionQuestion,
		Questions: []agent.Question{{Key: "choice", Text: "Which option?"}}})
	b.waitFor(t, "the question", func() bool { return b.Status(s.ID).Approvals == 1 })
	sc.emit(agent.ApprovalExpired{ID: "question"})
	b.waitFor(t, "the question to expire", func() bool { return b.Status(s.ID).Approvals == 0 })
	if !b.Status(s.ID).Running {
		t.Fatal("expiring a card ended the turn")
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if turn, _ := lastTurn(sc); turn.CollaborationMode != "plan" {
		t.Fatalf("sent with %q", turn.CollaborationMode)
	}
	if err := b.SetCollaborationMode(s.ID, "default"); err != nil {
		t.Fatal(err)
	}
	converse(t, b, sc, s.ID, "Implement the feature")
	if turn, _ := lastTurn(sc); turn.CollaborationMode != "default" {
		t.Fatalf("sent with %q", turn.CollaborationMode)
	}
	b.Close()
	b = openBench()
	if stored, _ := b.Session(s.ID); stored.CollaborationMode != "default" {
		t.Fatalf("after reopen: %+v", stored)
	}
}
