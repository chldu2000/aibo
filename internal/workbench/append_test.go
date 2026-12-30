package workbench_test

import (
	"errors"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// appends makes the fake take words while it works, in its own time.
func appends(b *bench) {
	in := agent.InputSupport{Acknowledged: true, WhileRunning: true}
	b.fake.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: in, agent.InputFile: in})
}

// A message the Agent took while it worked is recorded as of no turn: nothing
// says it is of the one that ran. The queue waits for the turn all the same,
// and sending the turn again leaves it out.
func TestAppendTaken(t *testing.T) {
	dir, sc := t.TempDir(), newScript()
	b := open(t, dir, sc.respond)
	appends(b)
	_, s := newSession(t, b)
	if b.Appends(s.ID) {
		t.Error("appends without a connection")
	}
	b.Send(s.ID, "one")
	received(t, sc, 1)
	if !b.Appends(s.ID) {
		t.Error("does not append")
	}
	held := holdSteers(b)
	queueUp(t, b, s.ID, "later")
	steer(t, b, s.ID, "more")
	h := held.next(t)
	if q := b.Queue(s.ID).Items; len(q) != 2 || q[1].State != model.QueuedSteering || !q[1].Appended {
		t.Fatalf("queue = %+v", q)
	}
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByResponse})
	b.waitFor(t, "it to be taken", func() bool { return queueText(b, s.ID) == "later" })
	if gotText(sc) != "one" {
		t.Error("the queue went on before the turn's end")
	}
	sc.endTurn()
	received(t, sc, 2)
	b.Stop(s.ID)
	b.idle(t, s.ID)
	b.Close()

	b = open(t, dir, newScript().respond)
	defer b.Close()
	ms := b.messages(t, s.ID)
	if len(ms) < 2 || ms[1].Text != "more" || !ms[1].Appended || ms[1].Steered || ms[1].TurnID != "" || ms[1].Delivery != model.Accepted {
		t.Errorf("messages = %+v", ms)
	}
}

func TestRetryLeavesAppended(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	appends(b)
	steer(t, b, s.ID, "more")
	b.waitFor(t, "it to be taken", func() bool { return len(b.Queue(s.ID).Items) == 0 && len(b.messages(t, s.ID)) == 2 })
	sc.endTurn()
	b.idle(t, s.ID)
	if err := b.Retry(s.ID); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 2)
	if gotText(sc) != "one|one" {
		t.Errorf("the Agent got %q", gotText(sc))
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// The Agent can hold a message for as long as it likes, past the turn's end:
// nothing else begins, and the connection stays. Taken then, it begins the
// next turn, and what the Agent was saying goes on in one message.
func TestAppendHeld(t *testing.T) {
	b, sc, s := running(t, workbench.Options{SteerWait: time.Millisecond})
	appends(b)
	held := holdSteers(b)
	queueUp(t, b, s.ID, "later")
	steer(t, b, s.ID, "more")
	h := held.next(t)
	sc.endTurn()
	b.waitFor(t, "the turn's end", func() bool { return len(b.TurnEnds(s.ID)) == 1 })
	h.emit(agent.ReplyDelta{ReplyID: "own", Text: "be"})
	time.Sleep(50 * time.Millisecond)
	if st := b.Status(s.ID); !st.Running || !st.Connected || gotText(sc) != "one" {
		t.Fatalf("status = %+v, the Agent got %q", st, gotText(sc))
	}
	if err := b.Send(s.ID, "x"); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("sent meanwhile: %v", err)
	}
	h.emit(agent.TurnStarted{InputID: h.turn.ID, By: agent.ByResponse})
	h.emit(agent.ReplyDelta{ReplyID: "own", Text: "gun"})
	h.emit(agent.ReplyDone{ReplyID: "own"})
	h.emit(agent.TurnEnded{Reason: agent.EndCompleted})
	received(t, sc, 2)
	ms, turns := b.messages(t, s.ID), turnsOf(t, b, s.ID)
	var own []string
	for _, m := range ms {
		if m.Kind == model.AgentReply && m.Text != "" {
			own = append(own, m.Text)
		}
		if m.Text == "more" && (m.Appended || m.TurnID != turns[1].ID) {
			t.Errorf("message = %+v, turns %+v", m, turns)
		}
	}
	if len(own) != 1 || own[0] != "begun" {
		t.Errorf("replies %q", own)
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// Stopped, the Agent lets go of what it held, and the message stays. One that
// says nothing does not keep the session.
func TestStopWhileAppended(t *testing.T) {
	b, sc, s := running(t, workbench.Options{SteerWait: 20 * time.Millisecond})
	appends(b)
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	h := held.next(t)
	h.emit(agent.SteerFailed{InputID: h.turn.ID, Err: agent.Undelivered(agent.ErrInputDropped)})
	q := wantState(t, b, s.ID, "more", model.QueuedNotSteered)
	if !errors.Is(q.Err, agent.ErrInputDropped) || !q.Appended {
		t.Errorf("queued = %+v", q)
	}
	if err := b.SteerQueued(s.ID, q.ID, q.Version); err != nil {
		t.Fatal(err)
	}
	held.next(t)
	sc.endTurn()
	b.waitFor(t, "the turn's end", func() bool { return len(b.TurnEnds(s.ID)) == 1 })
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, b, s.ID, "more", model.QueuedUnknown)
	b.idle(t, s.ID)
	if b.Status(s.ID).Connected || b.Queue(s.ID).Paused == workbench.NotPaused {
		t.Errorf("status = %+v, queue %+v", b.Status(s.ID), b.Queue(s.ID))
	}
}

// Waiting for an answer, or with what the Agent does not take while it works,
// a message can only be queued.
func TestCannotAppend(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	appends(b)
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CanSteer(s.ID, workbench.Outgoing{Text: "x", Attachments: []model.Attachment{image}}); !errors.Is(err, workbench.ErrSteerInput) {
		t.Errorf("an image: %v", err)
	}
	if err := b.CanSteer(s.ID, workbench.Outgoing{Text: "x"}); err != nil {
		t.Errorf("words: %v", err)
	}
	sc.emit(agent.ApprovalRequested{ID: "a", Action: "run", Options: []agent.ApprovalOption{{ID: "ok"}}})
	b.waitFor(t, "the approval", func() bool { return b.Status(s.ID).Approvals == 1 })
	if err := b.SteerMessage(s.ID, workbench.Outgoing{Text: "x"}); !errors.Is(err, workbench.ErrCannotSteer) {
		t.Errorf("waiting for an answer: %v", err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
}
