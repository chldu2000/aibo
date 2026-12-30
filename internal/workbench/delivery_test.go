package workbench_test

import (
	"errors"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/chldu2000/aibo/internal/workbench"
)

func turnsOf(t *testing.T, b *bench, id string) []model.Turn {
	t.Helper()
	turns, err := b.Turns(id)
	if err != nil {
		t.Fatal(err)
	}
	return turns
}

// acknowledging makes the fake confirm the input it gets.
func acknowledging(b *bench) {
	b.fake.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: {Acknowledged: true}})
}

// All that comes of a user message names its turn, which ends with the
// Agent's reason, across a restart.
func TestTurnsAreRecorded(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := open(t, dir, sc.respond)
	_, s := newSession(t, b)
	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndCompleted, Native: "end_turn"})

	b.Send(s.ID, "one")
	if turns := turnsOf(t, b, s.ID); len(turns) != 1 || !turns[0].EndedAt.IsZero() || turns[0].Succeeded() {
		t.Errorf("while it runs: %+v", turns)
	}
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "a"}, agent.ToolStarted{ToolID: "c", Name: "shell"},
		agent.ToolFinished{ToolID: "c"}, agent.PlanUpdated{PlanID: "p", Items: []agent.PlanItem{{Text: "x"}}})
	sc.endTurn()
	b.idle(t, s.ID)
	converse(t, b, sc, s.ID, "two", "b")
	b.Close()

	b = open(t, dir, newScript().respond)
	defer b.Close()
	turns, ms := turnsOf(t, b, s.ID), b.messages(t, s.ID)
	if len(turns) != 2 || len(ms) != 6 {
		t.Fatalf("turns = %+v, %d messages", turns, len(ms))
	}
	for i, m := range ms {
		want := turns[0].ID
		if i >= 4 {
			want = turns[1].ID
		}
		if m.TurnID == "" || m.TurnID != want {
			t.Errorf("message %d is of turn %q, want %q", i, m.TurnID, want)
		}
	}
	for _, turn := range turns {
		if !turn.Succeeded() || turn.Native != "end_turn" {
			t.Errorf("turn = %+v", turn)
		}
	}
	if _, err := b.Turns("none"); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("turns of no session: %v", err)
	}
}

// Only a turn that completed, with no error in it, succeeded.
func TestEndReasonsAreKept(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	last := func() model.Turn {
		turns := turnsOf(t, b, s.ID)
		return turns[len(turns)-1]
	}
	for _, e := range []agent.TurnEnded{
		{Reason: agent.EndLimited, Native: "max_tokens"},
		{Reason: agent.EndRefused, Native: "refusal"},
		{Reason: agent.EndFailed, Native: "failed"},
		{Native: "brand_new"},
		{},
	} {
		b.fake.EndTurnsWith(e)
		converse(t, b, sc, s.ID, "go")
		if turn := last(); turn.Succeeded() || turn.Reason != e.Reason || turn.Native != e.Native || turn.EndedAt.IsZero() {
			t.Errorf("%+v was kept as %+v", e, turn)
		}
	}

	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndCompleted})
	b.Send(s.ID, "go")
	sc.emit(agent.Failed{Message: "half of it"})
	sc.endTurn()
	b.idle(t, s.ID)
	if turn := last(); turn.Reason != agent.EndFailed {
		t.Errorf("completed after an error: %+v", turn)
	}

	b.Send(s.ID, "go")
	b.Stop(s.ID)
	b.idle(t, s.ID)
	if turn := last(); turn.Reason != agent.EndCanceled {
		t.Errorf("stopped: %+v", turn)
	}

	// Compacting is a turn, with no user message.
	n := len(turnsOf(t, b, s.ID))
	if err := b.Compact(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if turns := turnsOf(t, b, s.ID); len(turns) != n+1 || !turns[n].Succeeded() {
		t.Errorf("after compacting: %+v", turns)
	}
}

// An Agent that confirms nothing leaves a message submitted, even once
// its turn is done; one that does has it accepted, and says by what.
func TestDeliveryNeedsConfirmation(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	converse(t, b, sc, s.ID, "one", "a")
	if m := b.messages(t, s.ID)[0]; m.Delivery != model.Submitted || m.DeliveryBy != "" {
		t.Errorf("unconfirmed: %q by %q", m.Delivery, m.DeliveryBy)
	}

	acknowledging(b)
	b.Send(s.ID, "two")
	b.waitFor(t, "the confirmation", func() bool { return b.messages(t, s.ID)[2].Delivery == model.Accepted })
	if m := b.messages(t, s.ID)[2]; m.DeliveryBy != agent.ByResponse {
		t.Errorf("confirmed by %q", m.DeliveryBy)
	}
	turn, _ := lastTurn(sc)
	if rec := turnsOf(t, b, s.ID)[1]; rec.NativeID != "fake-"+turn.ID {
		t.Errorf("turn = %+v", rec)
	}
	// Confirmed, it stays so however the turn ends.
	b.fake.EndTurnsWith(agent.TurnEnded{Interrupted: true})
	sc.endTurn()
	b.idle(t, s.ID)
	if m := b.messages(t, s.ID)[2]; m.Delivery != model.Accepted {
		t.Errorf("after the turn: %q", m.Delivery)
	}
}

// The turn can end before Send returns, as its answer and the Agent's
// events race: neither undoes the other.
func TestConfirmationAfterTheTurn(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	b.Send(s.ID, "one")
	turn, _ := received(t, sc, 1)
	sc.emit(agent.Delivered{TurnID: "t_other", By: agent.ByEcho}, agent.TurnEnded{Reason: agent.EndCompleted})
	b.idle(t, s.ID)
	if m := b.messages(t, s.ID)[0]; m.Delivery != model.Submitted {
		t.Errorf("confirmed by another turn's: %q", m.Delivery)
	}
	sc.emit(agent.Delivered{TurnID: turn.ID, By: agent.ByEcho})
	b.waitFor(t, "the late confirmation", func() bool { return b.messages(t, s.ID)[0].Delivery == model.Accepted })
	sc.endTurn()
	if turns := turnsOf(t, b, s.ID); len(turns) != 1 || !turns[0].Succeeded() {
		t.Errorf("turns = %+v", turns)
	}
}

// received waits for the Agent to get n turns, and returns the last.
func received(t *testing.T, sc *script, n int) (agent.Turn, agent.StartOptions) {
	t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if turns, _ := sc.received(); len(turns) >= n {
			return lastTurn(sc)
		}
	}
	t.Fatal("the Agent never got the turn")
	return agent.Turn{}, agent.StartOptions{}
}

// A send that failed for certain can be tried again; any other failure
// leaves it unknown whether the Agent has the message.
func TestFailedDeliveries(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		err    error
		state  model.DeliveryState
		reason agent.EndReason
	}{
		{agent.Undelivered(boom), model.DeliveryFailed, agent.EndFailed},
		{boom, model.DeliveryUnknown, agent.EndUnknown},
	} {
		sc := newScript()
		b := open(t, t.TempDir(), sc.respond)
		_, s := newSession(t, b)
		b.fake.FailSends(tc.err)
		if err := b.Send(s.ID, "hi"); !errors.Is(err, boom) || err.Error() != "boom" {
			t.Errorf("send: %v", err)
		}
		m, turn := b.messages(t, s.ID)[0], turnsOf(t, b, s.ID)[0]
		if m.Delivery != tc.state || turn.Reason != tc.reason || turn.EndedAt.IsZero() {
			t.Errorf("%#v: delivery %q, turn %+v", tc.err, m.Delivery, turn)
		}

		// Tried again, it is the same turn, which goes on.
		b.fake.FailSends(nil)
		acknowledging(b)
		if err := b.Retry(s.ID); err != nil {
			t.Fatal(err)
		}
		sc.emit(agent.ReplyDone{ReplyID: "r", Text: "ok"})
		sc.endTurn()
		b.idle(t, s.ID)
		ms, turns := b.messages(t, s.ID), turnsOf(t, b, s.ID)
		if len(ms) != 2 || ms[0].Delivery != model.Accepted || ms[1].TurnID != ms[0].TurnID {
			t.Errorf("after retrying: %+v", ms)
		}
		if len(turns) != 1 || turns[0].ID != turn.ID || !turns[0].Succeeded() {
			t.Errorf("turns after retrying = %+v", turns)
		}
		b.Close()
	}
}

// A native session gone in the middle of a turn, unconfirmed: neither how
// the turn ended nor whether it had the message is known.
func TestLostTurnIsUnknown(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	b.fake.EndTurnsWith(agent.TurnEnded{Interrupted: true})
	b.Send(s.ID, "hi")
	sc.emit(agent.Failed{Message: "exit status 1", Exited: true})
	sc.endTurn()
	b.idle(t, s.ID)
	if m := b.messages(t, s.ID)[0]; m.Delivery != model.DeliveryUnknown {
		t.Errorf("delivery = %q", m.Delivery)
	}
	if turn := turnsOf(t, b, s.ID)[0]; turn.Reason != agent.EndUnknown || turn.EndedAt.IsZero() {
		t.Errorf("turn = %+v", turn)
	}
}

// A message stopped before it was recorded leaves no turn.
func TestCanceledStartLeavesNoTurn(t *testing.T) {
	b := open(t, t.TempDir(), newScript().respond)
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldStarts()
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "hi"})
	b.Stop(s.ID)
	release()
	if err := result(t, done); !errors.Is(err, workbench.ErrSendCanceled) {
		t.Errorf("send: %v", err)
	}
	if turns := turnsOf(t, b, s.ID); len(turns) != 0 {
		t.Errorf("turns = %+v", turns)
	}
}

// The last message of a session from before turns were kept, sent again,
// makes its old group a turn, and leaves the others as they were.
func TestRetryFromBeforeTurns(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.AddWorkspace(model.Workspace{ID: "w", Path: t.TempDir(), CreatedAt: now})
	st.CreateSession(model.Session{ID: "s", WorkspaceID: "w", Agent: fake.Kind, CreatedAt: now, ActiveAt: now})
	for _, k := range []model.MessageKind{model.UserMessage, model.AgentReply, model.UserMessage, model.AgentReply} {
		st.AppendMessage("s", model.Message{Kind: k, State: model.Done, Text: string(k), CreatedAt: now})
	}
	st.Close()

	sc := newScript()
	b := open(t, dir, sc.respond)
	defer b.Close()
	if err := b.Retry("s"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "again"})
	sc.endTurn()
	b.idle(t, "s")
	ms, turns := b.messages(t, "s"), turnsOf(t, b, "s")
	if len(ms) != 5 || len(turns) != 1 {
		t.Fatalf("messages = %+v, turns = %+v", ms, turns)
	}
	for i, m := range ms {
		want := ""
		if i >= 2 {
			want = turns[0].ID
		}
		if m.TurnID != want {
			t.Errorf("message %d is of turn %q, want %q", i, m.TurnID, want)
		}
	}
	if ms[0].Delivery != model.NotTracked || ms[2].Delivery != model.Submitted {
		t.Errorf("deliveries = %q, %q", ms[0].Delivery, ms[2].Delivery)
	}
}

// What the Agent can do with input is what its session declares, and
// nothing before one is connected.
func TestInputSupport(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	acknowledging(b)
	if in := b.InputSupport(s.ID); in != nil {
		t.Errorf("before connecting: %+v", in)
	}
	converse(t, b, sc, s.ID, "hi")
	in := b.InputSupport(s.ID)
	if !in[agent.InputText].Acknowledged || in[agent.InputText].Steer || in[agent.InputImage] != (agent.InputSupport{}) {
		t.Errorf("declared: %+v", in)
	}
	b.fake.SetInputs(nil)
	if in := b.InputSupport(s.ID); len(in) != 0 {
		t.Errorf("declaring nothing: %+v", in)
	}
	if in := b.InputSupport("none"); in != nil {
		t.Errorf("of no session: %+v", in)
	}
}
