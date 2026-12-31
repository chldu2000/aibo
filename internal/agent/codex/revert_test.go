package codex

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// A revert counts only once the thread's turns show it. The answers here are
// guesses at Codex's: TestContractRevert records the real ones.
func TestRevert(t *testing.T) {
	empty := json.RawMessage(`{}`)
	for name, c := range map[string]struct {
		answer json.RawMessage
		read   []string
		done   bool
		// undone: certainly nothing was dropped
		undone bool
	}{
		"told at once":     {started("T1", "", "n1"), nil, true, false},
		"told when read":   {empty, []string{"n1"}, true, false},
		"nothing dropped":  {empty, []string{"n1", "n2"}, false, true},
		"dropped too much": {empty, []string{"n0"}, false, false},
		"never told":       {empty, nil, false, false},
	} {
		sc := newScripted(func(method string, _ json.RawMessage) any {
			if method == "thread/read" {
				return started("T1", "", c.read...)
			}
			return c.answer
		})
		s := newTestSession(sc)
		err := s.Revert(t.Context(), agent.RevertPoint{Before: "n2", Keep: "n1"})
		if (err == nil) != c.done || agent.IsUndelivered(err) != c.undone {
			t.Errorf("%s: %v", name, err)
		}
		calls := sc.called("thread/revert")
		if len(calls) != 1 {
			t.Fatalf("%s: %d calls", name, len(calls))
		}
		var asked struct{ ThreadID, BeforeTurnID string }
		json.Unmarshal(calls[0], &asked)
		if asked.ThreadID != s.id || asked.BeforeTurnID != "n2" {
			t.Errorf("%s: asked %s", name, calls[0])
		}
	}
}

func TestRevertNeedsAnIdleThread(t *testing.T) {
	sc := newScripted(func(string, json.RawMessage) any { return nil })
	s := newTestSession(sc)
	s.running = true
	if err := s.Revert(t.Context(), agent.RevertPoint{}); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("while a turn runs: %v", err)
	}
	s.running, s.closed = false, true
	if err := s.Revert(t.Context(), agent.RevertPoint{}); !errors.Is(err, agent.ErrClosed) || !agent.IsUndelivered(err) {
		t.Errorf("closed: %v", err)
	}
	if n := len(sc.called("thread/revert")); n != 0 {
		t.Errorf("%d calls", n)
	}
}
