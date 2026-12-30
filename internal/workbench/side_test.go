package workbench_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// other is a second Agent, for sides across Agents.
type other struct{ *fake.Agent }

func (other) Kind() agent.Kind { return "other" }
func (other) Name() string     { return "Other" }

// While the session works, a side conversation with another Agent asks
// about it, read-only, and leaves it alone.
func TestSideOfARunningSession(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	b.fake.Branch(true)
	second := other{fake.New(echoes)}
	second.Branch(true)
	b.RegisterAgent(second)
	_, s := newSession(t, b)
	b.Send(s.ID, "plan it")
	sc.emit(agent.ReplyDone{ReplyID: "a", Text: "step one"}, agent.ReplyDelta{ReplyID: "b", Text: "half"},
		agent.ApprovalRequested{ID: "ask", ToolID: "t", Action: agent.ActionCommand, Options: []agent.ApprovalOption{{ID: "no", Kind: agent.Deny}}})
	b.waitFor(t, "the approval", func() bool { return b.Status(s.ID).Approvals == 1 })
	if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "queued"}); err != nil {
		t.Fatal(err)
	}

	x, err := b.AskSide(s.ID, 0, 0, "other")
	if err != nil {
		t.Fatal(err)
	}
	if !x.Temporary || !x.ReadOnly || x.Model != "" || x.Origin.Seq != 2 || x.Origin.Kind != model.Side {
		t.Errorf("side = %+v, origin %+v", x, x.Origin)
	}
	b.say(t, x.ID, "why?")
	b.say(t, x.ID, "and then?")
	if starts := second.Starts(); len(starts) != 1 || !starts[0].ReadOnly {
		t.Errorf("starts = %+v", starts)
	}
	ms := b.messages(t, x.ID)
	if said(ms) != "why?|re: why?|and then?|re: and then?" || len(ms[0].Refs) != 1 || len(ms[2].Refs) != 0 {
		t.Errorf("messages = %+v", ms)
	}
	out, isErr, err := fake.CallTool(t.Context(), second.Starts()[0].MCP, "read_reference", map[string]any{"ref_id": ms[0].Refs[0]})
	if err != nil || isErr || !strings.Contains(out, "step one") || strings.Contains(out, "half") {
		t.Errorf("read %q, %v", out, err)
	}

	// The session has all it had, and nothing more.
	if st := b.Status(s.ID); !st.Running || st.Approvals != 1 || len(b.Queue(s.ID).Items) != 1 || said(b.messages(t, s.ID)) != "plan it|step one|half" {
		t.Errorf("status %+v, messages %s", st, said(b.messages(t, s.ID)))
	}
	if b.Status(x.ID).Approvals != 0 || len(b.Drafts(s.ID)) != 0 {
		t.Error("the side conversation got into the session")
	}
	// It is in no list but the session's own.
	if len(b.Sessions()) != 1 || len(b.Sides(s.ID)) != 1 {
		t.Errorf("%d sessions, %d sides", len(b.Sessions()), len(b.Sides(s.ID)))
	}
	if found, _, _ := b.SearchSessions("then", 0); len(found) != 0 {
		t.Errorf("found = %+v", found)
	}
	if err := b.Approve(s.ID, "ask", "no", ""); err != nil {
		t.Error(err)
	}
	b.Stop(s.ID)
	b.idle(t, s.ID)
}

// Only an Agent that can be held to reading is offered or taken.
func TestSideNeedsReadOnly(t *testing.T) {
	b := open(t, t.TempDir(), echoes)
	defer b.Close()
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	if as := b.SideAgents(); len(as) != 0 {
		t.Errorf("offered %+v", as)
	}
	if _, err := b.AskSide(s.ID, 0, 0, fake.Kind); !errors.Is(err, workbench.ErrCannotSide) {
		t.Errorf("AskSide = %v", err)
	}
	b.fake.Branch(true)
	if as := b.SideAgents(); len(as) != 1 {
		t.Errorf("offered %+v", as)
	}
	x, err := b.AskSide(s.ID, 0, 0, fake.Kind)
	if err != nil {
		t.Fatal(err)
	}
	// No longer able, it is not started.
	b.fake.Branch(false)
	starts := len(b.fake.Starts())
	if err := b.Send(x.ID, "hi"); !errors.Is(err, workbench.ErrCannotSide) || len(b.fake.Starts()) != starts {
		t.Errorf("Send = %v", err)
	}
}

// What a side conversation's Agent asks for is refused, unseen, and nothing
// lifts its hold.
func TestSideAllowsNothing(t *testing.T) {
	refused := make(chan fake.Decision, 1)
	var b *bench
	b = open(t, t.TempDir(), func(ctx context.Context, o agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		if o.ReadOnly {
			emit(agent.ModeReported{ID: "locked"})
			emit(agent.ApprovalRequested{ID: "ask", ToolID: "t", Action: agent.ActionEdit,
				Options: []agent.ApprovalOption{{ID: "yes", Kind: agent.AllowOnce}, {ID: "no", Kind: agent.Deny}}})
			select {
			case d := <-b.fake.Decisions():
				refused <- d
			case <-ctx.Done():
				return
			}
		}
		echoes(ctx, o, turn, emit)
	})
	defer b.Close()
	b.fake.Branch(true)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	x, err := b.AskSide(s.ID, 0, 0, fake.Kind)
	if err != nil {
		t.Fatal(err)
	}
	b.say(t, x.ID, "write it")
	if d := <-refused; d.OptionID != "no" {
		t.Errorf("answered %+v", d)
	}
	if err := b.SetMode(x.ID, fake.ModeAuto); !errors.Is(err, workbench.ErrReadOnlySession) {
		t.Errorf("SetMode = %v", err)
	}
	if err := b.Send(x.ID, "/clear"); !errors.Is(err, workbench.ErrReadOnlySession) {
		t.Errorf("a command: %v", err)
	}
	if got, _ := b.Session(x.ID); got.Mode != "" {
		t.Errorf("mode = %q", got.Mode)
	}
}

// Saved, it is a session like any other, in the same native session, and no
// longer held.
func TestSaveSide(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	x, err := b.AskSide(s.ID, 0, 0, fake.Kind)
	if err != nil {
		t.Fatal(err)
	}
	b.say(t, x.ID, "why?")
	if err := b.SaveSide(x.ID); err != nil {
		t.Fatal(err)
	}
	if len(b.Sessions()) != 2 || len(b.Sides(s.ID)) != 0 {
		t.Errorf("%d sessions, %d sides", len(b.Sessions()), len(b.Sides(s.ID)))
	}
	b.say(t, x.ID, "on")
	saved, _ := b.Session(x.ID)
	starts := b.fake.Starts()
	if last := starts[len(starts)-1]; last.ReadOnly || last.ResumeID != saved.NativeIDs[0] {
		t.Errorf("start = %+v", last)
	}
	if err := b.SaveSide(x.ID); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("saved twice: %v", err)
	}
	b.Close()
	b = branching(t, dir)
	if got, ok := b.Session(x.ID); !ok || got.Temporary || got.ReadOnly || got.Origin == nil {
		t.Errorf("after a restart: %+v", got)
	}
}

// Closed, a side conversation is gone, unless its answer was referenced:
// then the reference still reads it.
func TestDiscardSide(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	side := func(text string) string {
		t.Helper()
		x, err := b.AskSide(s.ID, 0, 0, fake.Kind)
		if err != nil {
			t.Fatal(err)
		}
		b.say(t, x.ID, text)
		return x.ID
	}
	gone, kept, left, leftRef, withIt := side("a"), side("b"), side("c"), side("d"), ""
	for _, id := range []string{kept, leftRef} {
		if _, err := b.ReferenceSession(id, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{gone, kept} {
		if err := b.DiscardSide(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := b.Session(gone); ok {
		t.Error("not deleted")
	}
	if x, ok := b.Session(kept); !ok || !x.Archived || x.Temporary || x.ReadOnly {
		t.Errorf("referenced: %+v", x)
	}
	if err := b.DiscardSide(s.ID); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("discarding a session: %v", err)
	}
	b.Close()

	// Those left when aibo ends go the same way.
	b = branching(t, dir)
	if _, ok := b.Session(left); ok || len(b.Sides(s.ID)) != 0 {
		t.Error("left over")
	}
	if x, ok := b.Session(leftRef); !ok || !x.Archived {
		t.Errorf("referenced: %+v", x)
	}
	if got := len(b.Drafts(s.ID)); got != 2 {
		t.Errorf("%d references back", got)
	}
	// And with their session.
	withIt = side("e")
	if n := b.ReferencesTo(s.ID); n != 2 {
		t.Errorf("%d references would break", n)
	}
	if err := b.DeleteSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Session(withIt); ok {
		t.Error("it outlived its session")
	}
}
