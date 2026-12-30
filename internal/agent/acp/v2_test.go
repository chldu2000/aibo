package acp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// send begins a turn, and returns the prompt as the peer got it.
func send(t *testing.T, s agent.Session, w *wire, id string) envelope {
	t.Helper()
	if err := s.Send(t.Context(), agent.Turn{ID: id, Text: id}); err != nil {
		t.Fatal(err)
	}
	return w.expect("session/prompt")
}

func appendTo(t *testing.T, s agent.Session, w *wire, id string) envelope {
	t.Helper()
	if err := s.(agent.Appender).Append(t.Context(), agent.Turn{ID: id, Text: id}); err != nil {
		t.Fatal(err)
	}
	return w.expect("session/prompt")
}

// An accepted prompt is no end of the turn: only the idle that follows the
// work is, whichever of answer, echo and states comes first.
func TestV2TurnEnds(t *testing.T) {
	s, w := connected(t)

	m := send(t, s, w, "one")
	var p struct {
		SessionID, IdempotencyKey string
		Prompt                    []block
	}
	if json.Unmarshal(m.Params, &p) != nil || p.SessionID != "s1" || len(p.IdempotencyKey) != 36 || len(p.Prompt) != 1 || p.Prompt[0].Text != "one" {
		t.Errorf("prompt = %s", m.Params)
	}
	w.answer(m, `{"messageId":"u1"}`)
	want(t, s, "delivered one")
	w.state("idle") // as it was: nothing has begun
	quiet(t, s)
	if err := s.Send(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("Send while accepted = %v", err)
	}
	w.state("running")
	w.say("a1", "Hel")
	w.say("a1", "lo")
	w.state("requires_action")
	w.state("brand_new") // never idle
	want(t, s, "reply m:a1 Hel", "reply m:a1 lo")
	quiet(t, s)
	w.idle("end_turn")
	want(t, s, "done m:a1", "ended completed")
	w.idle("end_turn") // told twice, it ends nothing
	quiet(t, s)

	// All of the work comes before the answer: the echo tells whose it was.
	m = send(t, s, w, "two")
	w.state("running")
	w.echo("u2")
	w.say("a2", "done already")
	w.idle("end_turn")
	want(t, s, "reply m:a2 done already", "done m:a2")
	quiet(t, s)
	w.answer(m, `{"messageId":"u2"}`)
	want(t, s, "delivered two", "ended completed")

	// Without an echo nothing does, and the turn does not read as completed.
	m = send(t, s, w, "three")
	w.state("running")
	w.idle("end_turn")
	w.answer(m, `{"messageId":"u3"}`)
	want(t, s, "delivered three", "ended ")
}

func TestV2StopReasons(t *testing.T) {
	s, w := connected(t)
	for _, tc := range []struct {
		idle string
		want []string
	}{
		{`"stopReason":"max_tokens"`, []string{"ended limited"}},
		{`"stopReason":"max_turn_requests"`, []string{"ended limited"}},
		{`"stopReason":"refusal"`, []string{"ended refused"}},
		{`"stopReason":"cancelled"`, []string{"ended canceled interrupted"}},
		{`"stopReason":"brand_new"`, []string{"ended "}},
		{`"stopReason":null`, []string{"ended "}},
		{`"stopReason":"error","error":{"code":-32603,"message":"boom"}`, []string{"error ACP -32603: boom", "ended failed interrupted"}},
		{`"stopReason":"error","error":{"code":-32000,"message":"sign in"}`, []string{"agent.NotLoggedIn", "error ACP -32000: sign in", "ended failed interrupted"}},
	} {
		w.answer(send(t, s, w, "x"), `{"messageId":"u"}`)
		w.state("running")
		w.update(`{"sessionUpdate":"state_update","state":"idle",` + tc.idle + `}`)
		want(t, s, append([]string{"delivered x"}, tc.want...)...)
	}
	// Work whose state the Agent lost sight of can have ended unseen.
	w.answer(send(t, s, w, "x"), `{"messageId":"u"}`)
	w.state("running")
	w.state("unknown")
	w.idle("end_turn")
	want(t, s, "delivered x", "ended ")
}

// A prompt turned down, dropped, or answered without a messageId.
func TestV2PromptErrors(t *testing.T) {
	s, w := connected(t)
	w.fail(send(t, s, w, "x"), -32603, "no")
	want(t, s, "error ACP -32603: no", "ended failed interrupted")
	w.fail(send(t, s, w, "x"), -32800, "cancelled")
	want(t, s, "ended canceled interrupted")
	w.fail(send(t, s, w, "x"), -32000, "sign in")
	want(t, s, "agent.NotLoggedIn", "error ACP -32000: sign in", "ended failed interrupted")
	w.answer(send(t, s, w, "x"), `{}`)
	want(t, s, "ended ")
}

// An appended message the Agent takes into the work that runs.
func TestV2AppendJoins(t *testing.T) {
	s, w := connected(t)
	if err := s.(agent.Appender).Append(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrNoTurnToSteer) || !agent.IsUndelivered(err) {
		t.Errorf("Append without a turn = %v", err)
	}
	first := send(t, s, w, "one")
	w.answer(first, `{"messageId":"u1"}`)
	w.state("running")
	want(t, s, "delivered one")
	m := appendTo(t, s, w, "more")
	key := func(m envelope) string {
		var p struct{ IdempotencyKey string }
		json.Unmarshal(m.Params, &p)
		return p.IdempotencyKey
	}
	if key(m) == key(first) {
		t.Error("two messages share a key")
	}
	w.answer(m, `{"messageId":"u2"}`)
	want(t, s, "delivered more")
	w.say("a1", "both")
	w.idle("end_turn")
	want(t, s, "reply m:a1 both", "done m:a1", "ended completed")

	// Taken in before the work ended, and answered after: the echo tells.
	w.answer(send(t, s, w, "two"), `{"messageId":"u3"}`)
	w.state("running")
	m = appendTo(t, s, w, "late")
	w.echo("u4")
	w.idle("end_turn")
	want(t, s, "delivered two", "ended completed")
	w.answer(m, `{"messageId":"u4"}`)
	want(t, s, "delivered late")
	quiet(t, s)
}

// Messages held until the work ends begin work of their own: the turn before
// ends without them, and what they bring is told only as theirs.
func TestV2AppendHeld(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	a := appendTo(t, s, w, "a")
	b := appendTo(t, s, w, "b")
	w.idle("end_turn")
	want(t, s, "delivered one", "ended completed")
	quiet(t, s) // whatever became of them is not known yet

	// The work begins, and tells of itself, before the answer comes.
	w.state("running")
	w.say("r1", "for a")
	quiet(t, s)
	w.echo("ua")
	w.answer(a, `{"messageId":"ua"}`)
	want(t, s, "started a", "reply m:r1 for a")
	w.idle("end_turn")
	want(t, s, "done m:r1", "ended completed")

	w.answer(b, `{"messageId":"ub"}`) // answered before it begins, no echo yet
	w.state("running")
	w.echo("ub")
	want(t, s, "started b")
	w.idle("refusal")
	want(t, s, "ended refused")
}

// Held messages can be taken together, into one work.
func TestV2AppendTogether(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	a, b := appendTo(t, s, w, "a"), appendTo(t, s, w, "b")
	w.idle("end_turn")
	w.state("running")
	w.echo("ua")
	w.echo("ub")
	w.answer(b, `{"messageId":"ub"}`)
	w.answer(a, `{"messageId":"ua"}`)
	want(t, s, "delivered one", "ended completed", "started a", "delivered b")
	w.idle("end_turn")
	want(t, s, "ended completed")
}

// What cannot be told is said so: the message may be with the Agent.
func TestV2AppendUnknown(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	m := appendTo(t, s, w, "a")
	w.idle("end_turn")
	want(t, s, "delivered one", "ended completed")
	w.answer(m, `{"messageId":"ua"}`)
	want(t, s, "failed a")

	w.answer(send(t, s, w, "two"), `{"messageId":"u2"}`)
	w.state("running")
	w.fail(appendTo(t, s, w, "b"), -32603, "no")
	want(t, s, "delivered two", "failed b undelivered")
	w.answer(appendTo(t, s, w, "c"), `{}`)
	want(t, s, "failed c")
	w.idle("end_turn")
	want(t, s, "ended completed")
}

// A stop ends the work with its idle, and drops what was held.
func TestV2Interrupt(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	w.say("a1", "half")
	want(t, s, "delivered one", "reply m:a1 half")
	held := appendTo(t, s, w, "held")
	if err := s.Interrupt(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.expect("session/cancel")
	if err := s.(agent.Appender).Append(t.Context(), agent.Turn{Text: "x"}); !agent.IsUndelivered(err) {
		t.Errorf("Append to a turn being stopped = %v", err)
	}
	quiet(t, s) // the turn goes on until the Agent says
	w.fail(held, -32800, "cancelled")
	w.idle("cancelled")
	want(t, s, "failed held undelivered", "ended canceled interrupted")

	// Accepted, but not begun: no idle need come.
	w.answer(send(t, s, w, "two"), `{"messageId":"u2"}`)
	want(t, s, "delivered two")
	if err := s.Interrupt(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.expect("session/cancel")
	want(t, s, "ended canceled interrupted")
	if err := s.Interrupt(t.Context()); err != nil { // nothing to stop
		t.Fatal(err)
	}
	w.answer(send(t, s, w, "three"), `{"messageId":"u3"}`)
	want(t, s, "delivered three")
}

// A connection lost ends the turn, how is not known.
func TestV2Disconnect(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	want(t, s, "delivered one")
	appendTo(t, s, w, "held")
	w.conn.Close()
	if _, ok := event(t, s).(agent.Failed); !ok {
		t.Error("the loss is not told")
	}
	want(t, s, "ended  interrupted")
	if _, ok := <-s.Events(); ok {
		t.Error("events after the end")
	}
	if err := s.Send(t.Context(), agent.Turn{Text: "x"}); !agent.IsUndelivered(err) {
		t.Errorf("Send = %v", err)
	}
}

// Work no prompt began shows, as no turn; closing tells the Agent.
func TestV2AgentWorkAndClose(t *testing.T) {
	s, w := connected(t)
	w.state("running")
	w.say("a1", "by myself")
	w.idle("end_turn")
	want(t, s, "reply m:a1 by myself", "done m:a1")
	quiet(t, s)
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	w.expect("session/close")
	select {
	case <-closed:
	case <-time.After(peerWait):
		t.Fatal("Close did not return")
	}
}

// A resumed session tells the state it is in before the answer; an old
// stopReason ends nothing, and the answer's lists replace all told before.
func TestV2Resume(t *testing.T) {
	p := newPeers(t, PolicyV2)
	ch := p.start(agent.StartOptions{ResumeID: "s1"})
	w := p.accept()
	w.answer(w.expect("initialize"), hello2)
	m := w.expect("session/resume")
	if strings.Contains(string(m.Params), "replayFrom") {
		t.Errorf("asks to replay: %s", m.Params)
	}
	w.update(`{"sessionUpdate":"available_commands_update","availableCommands":[{"type":"command","name":"old","description":""}]}`)
	w.idle("end_turn")
	w.answer(m, `{}`)
	s, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	var commands []agent.Command
	for {
		select {
		case ev := <-s.Events():
			switch e := ev.(type) {
			case agent.CommandsChanged:
				commands = e.Commands
			case agent.NativeSessionStarted:
			default:
				t.Errorf("unexpected event %q", short(ev))
			}
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}
	if len(commands) != 0 {
		t.Errorf("commands = %+v", commands)
	}
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	w.idle("end_turn")
	want(t, s, "delivered one", "ended completed")

	ch = p.start(agent.StartOptions{ResumeID: "gone"})
	w = p.accept()
	w.answer(w.expect("initialize"), hello2)
	w.fail(w.expect("session/resume"), -32002, "not found")
	if _, err := p.result(ch); !errors.Is(err, agent.ErrResumeFailed) {
		t.Errorf("Start = %v", err)
	}
}

// What an Agent tells of a new session before its answer names it is kept,
// but for the lists, which the answer has.
func TestV2EarlyUpdates(t *testing.T) {
	p := newPeers(t, PolicyV2)
	ch := p.start(agent.StartOptions{})
	w := p.accept()
	w.answer(w.expect("initialize"), hello2)
	m := w.expect("session/new")
	w.state("running")
	w.say("a1", "welcome")
	w.answer(m, new2)
	s, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	want(t, s, "agent.NativeSessionStarted", "reply m:a1 welcome")
	told, ok := event(t, s).(agent.CommandsChanged)
	if !ok || len(told.Commands) != 1 || told.Commands[0].Name != "review" {
		t.Errorf("commands = %+v", told)
	}
	if r, ok := event(t, s).(agent.SettingsReported); !ok || r.Model != "a" {
		t.Errorf("settings = %+v", r)
	}
}
