package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// The events about a goal are written here after the program's description of
// them; TestContractGoalWireClaude records the real ones.

const (
	worked   = `{"type":"assistant","uuid":"m1","message":{"id":"a","model":"claude-haiku-4-5","content":[]}}`
	aborted  = `{"type":"result","subtype":"error_during_execution","terminal_reason":"aborted_streaming"}`
	nullGoal = `{"type":"active_goal","value":null}`
)

func (w *wire) goalTurn(t *testing.T, text string) {
	t.Helper()
	if err := w.Send(t.Context(), agent.Turn{Text: text, Command: &agent.Command{Name: "goal", Handling: agent.ByGoal}}); err != nil {
		t.Fatal(err)
	}
	w.wrote(t)
}

// news has the session receive lines, and returns the last thing they told of
// the goal, if anything.
func (w *wire) news(lines ...string) (goal *agent.Goal, told bool) {
	for _, l := range lines {
		for _, e := range w.receive([]byte(l)) {
			if g, ok := e.(agent.GoalChanged); ok {
				goal, told = g.Goal, true
			}
		}
	}
	return goal, told
}

func wantGoal(t *testing.T, what string, got *agent.Goal, want agent.Goal) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

// Told by Claude Code: not yet, and why, then reached.
func TestGoalReached(t *testing.T) {
	w := newWire()
	w.goalTurn(t, "tests pass")
	g, _ := w.news(worked)
	wantGoal(t, "sent", g, agent.Goal{Text: "tests pass", Status: agent.GoalActive})
	g, _ = w.news(`{"type":"active_goal","value":{"condition":"tests pass","iterations":2,"last_reason":"one fails"}}`)
	wantGoal(t, "checked", g, agent.Goal{Text: "tests pass", Status: agent.GoalActive, Checks: 2, Reason: "one fails"})
	g, _ = w.news(nullGoal)
	wantGoal(t, "met", g, agent.Goal{Text: "tests pass", Status: agent.GoalReached, Checks: 2, Reason: "one fails"})
	if _, told := w.news(completed); told {
		t.Error("the turn's end changed a goal reached")
	}
}

// Of a goal Claude Code never spoke of, its turn's end does not say that it is
// reached. A turn that never asked the model did not take it.
func TestGoalUnsaid(t *testing.T) {
	w := newWire()
	w.goalTurn(t, "x")
	g, _ := w.news(worked, completed)
	wantGoal(t, "silent", g, agent.Goal{Text: "x"})

	w = newWire()
	w.goalTurn(t, "x")
	if g, told := w.news(`{"type":"system","subtype":"init","session_id":"s"}`, completed); !told || g != nil {
		t.Errorf("turned down: %+v, %v", g, told)
	}
}

// Interrupted, the goal waits, and the next message goes on with it, until it
// is cleared.
func TestGoalWaitsAfterAStop(t *testing.T) {
	w := newWire()
	w.goalTurn(t, "x")
	w.news(worked, `{"type":"active_goal","value":{"condition":"x","iterations":1}}`)
	w.Interrupt(t.Context())
	g, _ := w.news(aborted)
	wantGoal(t, "stopped", g, agent.Goal{Text: "x", Status: agent.GoalWaiting, Checks: 1})
	if err := w.Send(t.Context(), agent.Turn{Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	g, _ = w.news(worked)
	wantGoal(t, "the next message", g, agent.Goal{Text: "x", Status: agent.GoalActive, Checks: 1})
	w.news(aborted)

	w.goalTurn(t, agent.GoalClear)
	if g, told := w.news(nullGoal, completed); !told || g != nil {
		t.Errorf("cleared: %+v, %v", g, told)
	}
	// Restored with a session resumed, before any turn.
	g, _ = w.news(`{"type":"system","subtype":"active_goal","value":{"condition":"y"}}`)
	wantGoal(t, "restored", g, agent.Goal{Text: "y", Status: agent.GoalWaiting})
	w.news(`{"type":"conversation_reset"}`)
	if w.parser.goal != nil {
		t.Error("the goal outlived its context")
	}
}

// changing calls SetModel while a turn runs, answers its requests in turn, and
// returns what else it sent, and its error.
func (w *wire) changing(t *testing.T, model, effort string, answers ...string) ([]string, error) {
	t.Helper()
	ch := make(chan error, 1)
	go func() { ch <- w.SetModel(t.Context(), model, effort) }()
	type request struct {
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype, Model string
			Settings       map[string]any
		}
	}
	var sent []string
	take := func() (last request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for d := json.NewDecoder(&w.out); ; {
			var r request
			if d.Decode(&r) != nil {
				return last
			}
			last = r
			sent = append(sent, fmt.Sprint(r.Request.Subtype, r.Request.Model, r.Request.Settings["effortLevel"]))
		}
	}
	for _, a := range answers {
		r := take()
		for deadline := time.Now().Add(5 * time.Second); r.RequestID == ""; r = take() {
			if time.Now().After(deadline) {
				t.Fatal("asked nothing")
			}
			time.Sleep(time.Millisecond)
		}
		w.mu.Lock()
		w.receive(fmt.Appendf(nil, `{"type":"control_response","response":{"request_id":%q,%s}}`, r.RequestID, a))
		w.mu.Unlock()
	}
	err := <-ch
	take()
	return sent, err
}

// The model changes while a turn runs, once Claude Code confirmed it. Turned
// down, wholly or for the effort alone, it is what it was.
func TestSetModelWhileRunning(t *testing.T) {
	const yes, no = `"subtype":"success"`, `"subtype":"error","error":"no such model"`
	w := newWire()
	w.model, w.running = "haiku", true
	if w.ModelTiming() != agent.ModelNextRequest {
		t.Error("timing")
	}
	sent, err := w.changing(t, "sonnet", "high", yes, yes)
	if err != nil || w.model != "sonnet" || fmt.Sprint(sent) != "[set_modelsonnet<nil> apply_flag_settingshigh get_settings<nil>]" {
		t.Errorf("sent %q, %v, model %q", sent, err, w.model)
	}
	sent, err = w.changing(t, "brand-new", "", no)
	if !agent.IsUndelivered(err) || w.model != "sonnet" || len(sent) != 3 || sent[1] != "set_modelsonnet<nil>" {
		t.Errorf("turned down: sent %q, %v, model %q", sent, err, w.model)
	}
	sent, err = w.changing(t, "", "max", yes, no)
	if err == nil || w.model != "sonnet" || len(sent) != 4 || sent[0] != "set_modeldefault<nil>" || sent[2] != "set_modelsonnet<nil>" {
		t.Errorf("the effort turned down: sent %q, %v, model %q", sent, err, w.model)
	}
	w.closing = true
	if err := w.SetModel(t.Context(), "x", ""); !errors.Is(err, agent.ErrClosed) {
		t.Errorf("closed: %v", err)
	}
}
