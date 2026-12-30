package workbench_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// steers makes the fake take words and files into a running turn.
func steers(b *bench) {
	in := agent.InputSupport{Acknowledged: true, WhileRunning: true, Steer: true}
	b.fake.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: in, agent.InputFile: in})
}

// heldSteers has the fake hand each input steered, and what emits events, to
// the test, which says what becomes of it.
type heldSteers chan heldSteer

type heldSteer struct {
	turn agent.Turn
	emit func(agent.Event)
}

func holdSteers(b *bench) heldSteers {
	h := make(heldSteers, 8)
	b.fake.SteerWith(func(turn agent.Turn, emit func(agent.Event)) error {
		h <- heldSteer{turn, emit}
		return nil
	})
	return h
}

func (h heldSteers) next(t *testing.T) heldSteer {
	t.Helper()
	select {
	case s := <-h:
		return s
	case <-time.After(time.Minute):
		t.Fatal("nothing was steered")
		return heldSteer{}
	}
}

// running is a session that takes steered messages, with "one" running.
func running(t *testing.T, o workbench.Options) (*bench, *script, model.Session) {
	t.Helper()
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, o)
	t.Cleanup(func() { b.Close() })
	steers(b)
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "one"); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 1)
	return b, sc, s
}

func steer(t *testing.T, b *bench, id, text string) {
	t.Helper()
	if err := b.SteerMessage(id, workbench.Outgoing{Text: text}); err != nil {
		t.Fatal(err)
	}
}

// wantState waits for the queue to hold just one message, text, in state.
func wantState(t *testing.T, b *bench, id, text string, state model.QueuedState) workbench.QueuedMessage {
	t.Helper()
	b.waitFor(t, text+" to be "+string(state), func() bool {
		q := b.Queue(id).Items
		return len(q) == 1 && q[0].Text == text && q[0].State == state
	})
	return b.Queue(id).Items[0]
}

// A message steered is recorded once confirmed, in the turn it joined, whose
// later replies follow it; the queue goes on only after that turn.
func TestSteerJoinsTheTurn(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	held := holdSteers(b)
	sc.emit(agent.ReplyDone{ReplyID: "r1", Text: "a"})
	queueUp(t, b, s.ID, "later")
	steer(t, b, s.ID, "more")
	h := held.next(t)
	if q := b.Queue(s.ID).Items; len(q) != 2 || q[1].State != model.QueuedSteering {
		t.Fatalf("queue = %+v", q)
	}
	for _, m := range b.messages(t, s.ID) {
		if m.Text == "more" {
			t.Error("recorded before it was confirmed")
		}
	}
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByEcho})
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByEcho}) // told twice, it is one
	b.waitFor(t, "it to join", func() bool { return queueText(b, s.ID) == "later" })
	sc.emit(agent.ReplyDone{ReplyID: "r2", Text: "b"})
	sc.endTurn()
	received(t, sc, 2)
	ms, turns := b.messages(t, s.ID), turnsOf(t, b, s.ID)
	if len(ms) != 5 || ms[2].Text != "more" || !ms[2].Steered || ms[2].Delivery != model.Accepted || ms[2].DeliveryBy != agent.ByEcho || ms[3].Text != "b" || ms[4].Text != "later" {
		t.Fatalf("messages = %+v", ms)
	}
	for _, m := range ms[:4] {
		if m.TurnID != turns[0].ID {
			t.Errorf("%q is of turn %q, not the first", m.Text, m.TurnID)
		}
	}
	if len(turns) != 2 || gotText(sc) != "one|later" {
		t.Errorf("%d turns; the Agent got %q", len(turns), gotText(sc))
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// Taken after the turn ended, the message begins the next, which counts as
// such; the queue waits for it, too.
func TestSteerAtTheBoundary(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	held := holdSteers(b)
	queueUp(t, b, s.ID, "later")
	steer(t, b, s.ID, "more")
	steer(t, b, s.ID, "and more")
	first, second := held.next(t), held.next(t)
	if first.turn.Text != "more" || second.turn.Text != "and more" {
		t.Errorf("handed over as %q, %q", first.turn.Text, second.turn.Text)
	}
	sc.endTurn()
	b.waitFor(t, "the turn's end", func() bool { return len(b.TurnEnds(s.ID)) == 1 })
	if !b.Status(s.ID).Running || gotText(sc) != "one" {
		t.Fatal("the session is not busy while messages are on their way")
	}
	if err := b.Send(s.ID, "x"); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("sent meanwhile: %v", err)
	}
	if err := b.Retry(s.ID); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("retried meanwhile: %v", err)
	}
	first.emit(agent.TurnStarted{InputID: first.turn.ID, By: agent.ByEcho})
	second.emit(agent.Delivered{TurnID: second.turn.ID, By: agent.ByEcho})
	first.emit(agent.ReplyDone{ReplyID: "r", Text: "b"})
	b.waitFor(t, "the reply", func() bool { return len(b.messages(t, s.ID)) == 4 })
	ms, turns := b.messages(t, s.ID), turnsOf(t, b, s.ID)
	if len(turns) != 2 || ms[1].Steered || !ms[2].Steered {
		t.Fatalf("turns = %+v, messages %+v", turns, ms)
	}
	for _, m := range ms[1:] {
		if m.TurnID != turns[1].ID {
			t.Errorf("%q is of turn %q, not the second", m.Text, m.TurnID)
		}
	}
	if gotText(sc) != "one" {
		t.Error("the queue went on during the second turn")
	}
	first.emit(agent.TurnEnded{Reason: agent.EndCompleted})
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
}

// What certainly did not join stays, and the queue goes past it; the user
// tries again or lets it wait.
func TestNotSteered(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	b.fake.SteerWith(func(agent.Turn, func(agent.Event)) error { return agent.Undelivered(agent.ErrNoTurnToSteer) })
	steer(t, b, s.ID, "more")
	q := wantState(t, b, s.ID, "more", model.QueuedNotSteered)
	if !errors.Is(q.Err, agent.ErrNoTurnToSteer) || b.Queue(s.ID).Paused != workbench.NotPaused {
		t.Errorf("queue = %+v", b.Queue(s.ID))
	}
	if err := b.SteerQueued(s.ID, q.ID, q.Version-1); !errors.Is(err, workbench.ErrQueueChanged) {
		t.Errorf("another window's: %v", err)
	}
	b.fake.SteerWith(nil)
	if err := b.SteerQueued(s.ID, q.ID, q.Version); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "it to join", func() bool { return len(b.Queue(s.ID).Items) == 0 })

	b.fake.SteerWith(func(turn agent.Turn, emit func(agent.Event)) error {
		emit(agent.SteerFailed{InputID: turn.ID, Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
		return nil
	})
	steer(t, b, s.ID, "again")
	q = wantState(t, b, s.ID, "again", model.QueuedNotSteered)
	queueUp(t, b, s.ID, "later")
	sc.endTurn()
	received(t, sc, 2)
	b.waitFor(t, "the queue to go past it", func() bool { return queueText(b, s.ID) == "again" })
	if err := b.QueueSteered(s.ID, q.ID, q.Version); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	received(t, sc, 3)
	if gotText(sc) != "one|later|again" {
		t.Errorf("the Agent got %q", gotText(sc))
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// What the Agent may have is never sent again by itself, nor does anything
// go on after it; the Agent telling late still settles it.
func TestSteerUnknown(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	h := held.next(t)
	h.emit(agent.SteerFailed{InputID: h.turn.ID, Err: errors.New("lost")})
	wantState(t, b, s.ID, "more", model.QueuedUnknown)
	queueUp(t, b, s.ID, "later")
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "more|later", workbench.PausedUnknown)
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByResponse})
	b.waitFor(t, "it to be settled", func() bool { return queueText(b, s.ID) == "later" })
	ms := b.messages(t, s.ID)
	if m := ms[len(ms)-1]; m.Text != "more" || !m.Steered || m.TurnID != ms[0].TurnID {
		t.Errorf("message = %+v", m)
	}
	if gotText(sc) != "one" || len(b.fake.Steers()) != 1 {
		t.Error("something was sent by itself")
	}
}

// An Agent that never tells does not keep the session: its native session is
// let go.
func TestSteerNeverSettled(t *testing.T) {
	b, sc, s := running(t, workbench.Options{SteerWait: time.Millisecond})
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	held.next(t)
	sc.endTurn()
	b.idle(t, s.ID)
	wantState(t, b, s.ID, "more", model.QueuedUnknown)
	wantQueue(t, b, s.ID, "more", workbench.PausedUnknown)
	if b.Status(s.ID).Connected {
		t.Error("the native session is still there")
	}
}

// The process gone, or aibo restarted, nothing tells of what was on its way.
func TestSteerLost(t *testing.T) {
	dir, sc := t.TempDir(), newScript()
	b := open(t, dir, sc.respond)
	steers(b)
	_, s := newSession(t, b)
	b.Send(s.ID, "one")
	received(t, sc, 1)
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	held.next(t)
	b.Close()
	b = open(t, dir, newScript().respond)
	defer b.Close()
	wantState(t, b, s.ID, "more", model.QueuedUnknown)
	wantQueue(t, b, s.ID, "more", workbench.PausedRestart)
	if err := b.ResumeQueue(s.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, b, s.ID, "more", model.QueuedUnknown)
	if b.Status(s.ID).Running {
		t.Error("it was sent again by itself")
	}
}

// Stopping pauses the queue whatever becomes of the message on its way.
func TestStopWhileSteering(t *testing.T) {
	b, _, s := running(t, workbench.Options{})
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	h := held.next(t)
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.CanSteer(s.ID, workbench.Outgoing{Text: "x"}); !errors.Is(err, workbench.ErrCannotSteer) {
		t.Errorf("steering a turn stopped: %v", err)
	}
	h.emit(agent.SteerFailed{InputID: h.turn.ID, Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
	wantState(t, b, s.ID, "more", model.QueuedNotSteered)
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "more", workbench.PausedStopped)
}

// Only a turn that takes messages, and only what the Agent declares, can be
// steered. What is refused is not in the queue.
func TestCanSteer(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	words := workbench.Outgoing{Text: "x"}
	refused := func(what string, o workbench.Outgoing, want error) {
		t.Helper()
		if err := b.CanSteer(s.ID, o); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
		if err := b.SteerMessage(s.ID, o); err == nil || len(b.Queue(s.ID).Items) != 0 {
			t.Errorf("%s: steered (%v), queue %+v", what, err, b.Queue(s.ID))
		}
	}
	if err := b.CanSteer(s.ID, words); err != nil {
		t.Errorf("words: %v", err)
	}
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	refused("an image", workbench.Outgoing{Text: "x", Attachments: []model.Attachment{image}}, workbench.ErrSteerInput)
	refused("a command", workbench.Outgoing{Command: "init"}, workbench.ErrSteerInput)

	sc.emit(agent.ApprovalRequested{ID: "a", Action: "run", Options: []agent.ApprovalOption{{ID: "ok"}}})
	b.waitFor(t, "the approval", func() bool { return b.Status(s.ID).Approvals == 1 })
	refused("waiting for an answer", words, workbench.ErrCannotSteer)
	sc.endTurn()
	b.idle(t, s.ID)
	refused("no turn", words, workbench.ErrCannotSteer)

	b.fake.SetInputs(nil)
	b.Send(s.ID, "two")
	received(t, sc, 2)
	refused("an Agent that declares nothing", words, workbench.ErrSteerInput)
	sc.endTurn()
	b.idle(t, s.ID)
}

// A message of the queue joins the turn, with what it carries, ahead of
// those before it.
func TestSteerQueued(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	queueUp(t, b, s.ID, "two", "three")
	q := b.Queue(s.ID).Items[1]
	b.EditingQueued("w", s.ID, q.ID)
	if err := b.CanSteerQueued(s.ID, q.ID); !errors.Is(err, workbench.ErrCannotSteer) {
		t.Errorf("while it is edited: %v", err)
	}
	b.EditingQueued("w", "", "")
	held := holdSteers(b)
	if err := b.SteerQueued(s.ID, q.ID, q.Version); err != nil {
		t.Fatal(err)
	}
	h := held.next(t)
	q = b.Queue(s.ID).Items[1]
	for what, err := range map[string]error{
		"steered twice": b.SteerQueued(s.ID, q.ID, q.Version),
		"removed":       b.RemoveQueued(s.ID, q.ID, q.Version),
		"edited":        b.EditQueued(s.ID, q.ID, q.Version, workbench.Outgoing{Text: "x"}, nil),
	} {
		if !errors.Is(err, workbench.ErrNoSuchQueued) {
			t.Errorf("%s on its way: %v", what, err)
		}
	}
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByResponse})
	b.waitFor(t, "it to join", func() bool { return queueText(b, s.ID) == "two" })
	sc.endTurn()
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
}

// Sending again repeats what began the turn, never what joined it.
func TestRetryLeavesSteered(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	steer(t, b, s.ID, "more")
	b.waitFor(t, "it to join", func() bool { return len(b.Queue(s.ID).Items) == 0 && len(b.messages(t, s.ID)) == 2 })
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

// References go with the message, and are delivered with it.
func TestSteerWithReference(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	steers(b)
	ws, s := newSession(t, b)
	ref := refTo(t, b, sc, ws, s.ID)
	if err := b.RemoveDraft(ref.ID); err != nil {
		t.Fatal(err)
	}
	n, _ := sc.received()
	b.Send(s.ID, "one")
	received(t, sc, len(n)+1)
	ref, err := b.ReferenceSession(ref.SourceID, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	steer(t, b, s.ID, "")
	b.waitFor(t, "it to join", func() bool { return len(b.messages(t, s.ID)) == 2 })
	if got := b.fake.Steers(); len(got) != 1 || !strings.Contains(got[0].Text, ref.ID) {
		t.Errorf("steered %+v", got)
	}
	if r, _ := b.Reference(ref.ID); r.State != model.Delivered || r.MessageSeq != 2 {
		t.Errorf("reference = %+v", r)
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// A connection superseded while a message is on its way stays until that is
// settled.
func TestAgentChangedWhileSteering(t *testing.T) {
	b, sc, s := running(t, workbench.Options{})
	held := holdSteers(b)
	steer(t, b, s.ID, "more")
	h := held.next(t)
	b.RegisterAgent(b.fake)
	sc.endTurn()
	b.waitFor(t, "the turn's end", func() bool { return len(b.TurnEnds(s.ID)) == 1 })
	if !b.Status(s.ID).Connected {
		t.Fatal("the native session was let go")
	}
	h.emit(agent.Delivered{TurnID: h.turn.ID, By: agent.ByResponse})
	b.idle(t, s.ID)
	if b.Status(s.ID).Connected || len(b.messages(t, s.ID)) != 2 {
		t.Error("the superseded native session is still there, or the message is not")
	}
}
