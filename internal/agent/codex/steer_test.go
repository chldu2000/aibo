package codex

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// steering is a session whose turn "native" runs; steer answers turn/steer.
func steering(t *testing.T, steer any) (*session, *scripted) {
	t.Helper()
	sc := newScripted(func(method string, _ json.RawMessage) any {
		if method == "turn/steer" {
			return steer
		}
		return map[string]any{"turn": map[string]any{"id": "native"}}
	})
	s := newTestSession(sc)
	if err := s.Send(t.Context(), agent.Turn{ID: "t_1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	next(t, s)
	return s, sc
}

// turn/steer names the running turn, and is confirmed by its answer.
func TestSteer(t *testing.T) {
	s, sc := steering(t, map[string]any{"turnId": "native"})
	turn := agent.Turn{ID: "t_2", Text: "only a.txt", Files: []agent.FileMention{{Path: "/w/a.txt", Rel: "a.txt"}}}
	if err := s.Steer(t.Context(), turn); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); e != (agent.Delivered{TurnID: "t_2", NativeID: "native", By: agent.ByResponse}) {
		t.Errorf("event = %#v", e)
	}
	var p struct {
		ThreadID, ExpectedTurnID, ClientUserMessageID string
		Input                                         []struct{ Type, Text string }
	}
	json.Unmarshal(sc.called("turn/steer")[0], &p)
	if p.ThreadID != "T1" || p.ExpectedTurnID != "native" || p.ClientUserMessageID != "t_2" ||
		len(p.Input) != 1 || p.Input[0].Text != withFiles(turn.Text, turn.Files) {
		t.Errorf("params = %+v", p)
	}
	// The message Codex adds to the turn confirms it too; one aibo gave no
	// ID confirms nothing.
	s.notify("T1", "item/completed", json.RawMessage(`{"item":{"type":"userMessage","id":"i","clientId":null}}`))
	s.notify("T1", "item/completed", json.RawMessage(`{"item":{"type":"userMessage","id":"i","clientId":"t_2"}}`))
	if e := next(t, s); e != (agent.Delivered{TurnID: "t_2", By: agent.ByEcho}) {
		t.Errorf("echo = %#v", e)
	}
	// Still the same turn.
	if err := s.Send(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("send while it runs: %v", err)
	}
}

// Without a turn that takes input, nothing goes to Codex.
func TestSteerWithoutATurn(t *testing.T) {
	for name, change := range map[string]func(*session){
		"ended":       func(s *session) { s.notify("T1", "turn/completed", json.RawMessage(`{"turn":{"status":"completed"}}`)) },
		"not started": func(s *session) { s.turn = "" },
		"stopping":    func(s *session) { s.interrupting = true },
		"a review":    func(s *session) { s.steerable = false },
	} {
		s, sc := steering(t, nil)
		change(s)
		err := s.Steer(t.Context(), agent.Turn{ID: "t_2", Text: "x"})
		if !errors.Is(err, agent.ErrNoTurnToSteer) || !agent.IsUndelivered(err) || len(sc.called("turn/steer")) != 0 {
			t.Errorf("%s: %v, %d calls", name, err, len(sc.called("turn/steer")))
		}
	}
}

// Of an answer that names another turn, nothing can be told.
func TestSteerAnsweredForAnotherTurn(t *testing.T) {
	s, _ := steering(t, map[string]any{"turnId": "other"})
	if err := s.Steer(t.Context(), agent.Turn{ID: "t_2", Text: "x"}); err == nil || agent.IsUndelivered(err) {
		t.Errorf("err = %v", err)
	}
}
