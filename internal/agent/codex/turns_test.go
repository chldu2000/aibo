package codex

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func TestEndReasons(t *testing.T) {
	for _, tc := range []struct {
		turn string
		want agent.TurnEnded
	}{
		{`{"status":"completed"}`, agent.TurnEnded{Reason: agent.EndCompleted, Native: "completed"}},
		{`{"status":"interrupted"}`, agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: "interrupted"}},
		{`{"status":"failed","error":{"message":"x","codexErrorInfo":"other"}}`, agent.TurnEnded{Reason: agent.EndFailed, Native: "failed"}},
		{`{"status":"failed","error":{"message":"x","codexErrorInfo":{"httpConnectionFailed":{}}}}`, agent.TurnEnded{Reason: agent.EndFailed, Native: "failed"}},
		{`{"status":"failed","error":{"message":"x","codexErrorInfo":"usageLimitExceeded"}}`, agent.TurnEnded{Reason: agent.EndLimited, Native: "usageLimitExceeded"}},
		{`{"status":"brandNew"}`, agent.TurnEnded{Native: "brandNew"}},
		{`{}`, agent.TurnEnded{}},
	} {
		evs := newThread().handle("turn/completed", json.RawMessage(`{"turn":`+tc.turn+`}`))
		if len(evs) == 0 || evs[len(evs)-1] != tc.want {
			t.Errorf("%s → %#v, want %#v", tc.turn, evs, tc.want)
		}
	}

	// Signed out, the adapter interrupts the turn: that is no user's stop.
	th := newThread()
	th.handle("error", json.RawMessage(`{"error":{"message":"x","codexErrorInfo":{"responseStreamConnectionFailed":{"httpStatusCode":401}}},"willRetry":true}`))
	evs := th.handle("turn/completed", json.RawMessage(`{"turn":{"status":"interrupted"}}`))
	if evs[len(evs)-1] != (agent.TurnEnded{Interrupted: true, Reason: agent.EndFailed, Native: "interrupted"}) {
		t.Errorf("signed out: %#v", evs)
	}
}

// turn/start's answer confirms the input, and names Codex's turn.
func TestSendIsConfirmed(t *testing.T) {
	sc := newScripted(func(string, json.RawMessage) any { return map[string]any{"turn": map[string]any{"id": "native"}} })
	s := newTestSession(sc)
	if err := s.Send(t.Context(), agent.Turn{ID: "t_1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); e != (agent.Delivered{TurnID: "t_1", NativeID: "native", By: agent.ByResponse}) {
		t.Errorf("event = %#v", e)
	}
	in := s.InputSupport()
	if x := in[agent.InputText]; !x.Acknowledged || !x.Steer || x.Priority {
		t.Errorf("declared for text: %+v", x)
	}
	if in[agent.InputImage].Steer || in[agent.InputCommand].Steer {
		t.Errorf("steers what no contract test covers: %+v", in)
	}
	if err := s.Send(t.Context(), agent.Turn{Text: "again"}); !errors.Is(err, agent.ErrBusy) || !agent.IsUndelivered(err) {
		t.Errorf("while a turn runs: %v", err)
	}
}

// "/clear" is confirmed once the new thread is there.
func TestResetIsConfirmed(t *testing.T) {
	sc := newScripted(func(string, json.RawMessage) any { return map[string]any{"thread": map[string]any{"id": "T2"}} })
	s := newTestSession(sc)
	if err := s.Send(t.Context(), agent.Turn{ID: "t_1", Command: &agent.Command{Name: "clear", Handling: agent.ByReset}}); err != nil {
		t.Fatal(err)
	}
	confirmed := false
	for {
		switch e := next(t, s).(type) {
		case agent.Delivered:
			confirmed = e.TurnID == "t_1"
		case agent.TurnEnded:
			if !confirmed || e.Reason != agent.EndCompleted {
				t.Errorf("confirmed = %v, end = %+v", confirmed, e)
			}
			return
		}
	}
}

// A server that exits with a turn running leaves its end unknown; a
// session let go by aibo stopped it.
func TestEndOfALostTurn(t *testing.T) {
	for closing, want := range map[bool]agent.EndReason{false: agent.EndUnknown, true: agent.EndCanceled} {
		s := newTestSession(newScripted(func(string, json.RawMessage) any { return nil }))
		s.running, s.closing = true, closing
		s.ended("")
		if e := next(t, s); e != (agent.TurnEnded{Interrupted: true, Reason: want}) {
			t.Errorf("closing %v: %#v", closing, e)
		}
	}
}
