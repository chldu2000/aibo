package codex

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// The answers here are written after the app-server's JSON schema;
// TestContractGoalWireCodex records the real ones.

// goalServer is an app-server that keeps one thread's goal, and refuses the
// methods in refuses.
type goalServer struct {
	*scripted
	goal    map[string]any
	refuses map[string]bool
}

func newGoalServer(status string) *goalServer {
	g := &goalServer{refuses: map[string]bool{}}
	if status != "" {
		g.goal = map[string]any{"objective": "tests pass", "status": status}
	}
	g.scripted = newScripted(func(method string, params json.RawMessage) any {
		var p struct{ Objective, Status string }
		json.Unmarshal(params, &p)
		switch method {
		case "thread/goal/set":
			next := map[string]any{"objective": p.Objective, "status": p.Status}
			if p.Objective == "" && g.goal != nil {
				next["objective"] = g.goal["objective"]
			}
			g.goal = next
		case "thread/goal/clear":
			g.goal = nil
			return map[string]any{"cleared": true}
		case "turn/start":
			return map[string]any{"turn": map[string]any{"id": "native"}}
		}
		return map[string]any{"goal": g.goal}
	})
	return g
}

// opened is a session of a thread that takes goals.
func opened(t *testing.T, g *goalServer, opts agent.StartOptions) (*session, agent.Event) {
	t.Helper()
	s := newTestSession(g.scripted)
	s.openGoal(t.Context(), opts)
	if len(s.events) == 0 {
		return s, nil
	}
	return s, next(t, s)
}

func told(text string, status agent.GoalStatus) agent.Event {
	return agent.GoalChanged{Goal: &agent.Goal{Text: text, Status: status}}
}

func sameGoal(got, want agent.Event) bool {
	a, ok := got.(agent.GoalChanged)
	b := want.(agent.GoalChanged)
	return ok && (a.Goal == nil) == (b.Goal == nil) && (a.Goal == nil || *a.Goal == *b.Goal)
}

// A thread taken up again does not work on by itself: a goal left active is
// paused. A fork has none, and a read-only thread is not asked.
func TestGoalAsAThreadStarts(t *testing.T) {
	for name, c := range map[string]struct {
		status string
		opts   agent.StartOptions
		want   agent.Event
		calls  []string
	}{
		"none":      {"", agent.StartOptions{}, agent.GoalChanged{}, []string{"thread/goal/get"}},
		"active":    {"active", agent.StartOptions{ResumeID: "T1"}, told("tests pass", agent.GoalPaused), []string{"thread/goal/get", "thread/goal/set"}},
		"reached":   {"complete", agent.StartOptions{ResumeID: "T1"}, told("tests pass", agent.GoalReached), []string{"thread/goal/get"}},
		"a budget":  {"budgetLimited", agent.StartOptions{ResumeID: "T1"}, told("tests pass", agent.GoalLimited), []string{"thread/goal/get"}},
		"unknown":   {"brandNew", agent.StartOptions{ResumeID: "T1"}, told("tests pass", agent.GoalUnsaid), []string{"thread/goal/get"}},
		"a fork":    {"active", agent.StartOptions{Fork: &agent.ForkPoint{}}, agent.GoalChanged{}, []string{"thread/goal/get", "thread/goal/set", "thread/goal/clear"}},
		"read-only": {"active", agent.StartOptions{ReadOnly: true}, nil, nil},
	} {
		g := newGoalServer(c.status)
		s, got := opened(t, g, c.opts)
		if c.want == nil && got != nil || c.want != nil && !sameGoal(got, c.want) {
			t.Errorf("%s: %#v", name, got)
		}
		if in := s.GoalSupport(); in.Goals != (c.want != nil) || in.Pauses != in.Goals {
			t.Errorf("%s: declared %+v", name, in)
		}
		var calls []string
		for _, r := range g.calls {
			calls = append(calls, r.Method)
		}
		if !slices.Equal(calls, c.calls) {
			t.Errorf("%s: called %v", name, calls)
		}
	}
}

// Setting, pausing, resuming and clearing each tell what the goal is then; a
// notification that came meanwhile is newer than the answer.
func TestGoalChanges(t *testing.T) {
	g := newGoalServer("")
	s, _ := opened(t, g, agent.StartOptions{})
	if err := s.SetGoal(t.Context(), "all green"); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); !sameGoal(e, told("all green", agent.GoalActive)) {
		t.Errorf("set: %#v", e)
	}
	var p map[string]any
	json.Unmarshal(g.called("thread/goal/set")[0], &p)
	if p["threadId"] != "T1" || p["objective"] != "all green" || p["status"] != "active" || p["origin"] != "user" {
		t.Errorf("params = %v", p)
	}
	s.PauseGoal(t.Context())
	if e := next(t, s); !sameGoal(e, told("all green", agent.GoalPaused)) {
		t.Errorf("paused: %#v", e)
	}
	s.ResumeGoal(t.Context())
	if e := next(t, s); !sameGoal(e, told("all green", agent.GoalActive)) {
		t.Errorf("resumed: %#v", e)
	}
	s.ClearGoal(t.Context())
	if e := next(t, s); !sameGoal(e, agent.GoalChanged{}) {
		t.Errorf("cleared: %#v", e)
	}

	s.notify("T1", "thread/goal/updated", json.RawMessage(`{"threadId":"T1","goal":{"objective":"x","status":"complete"}}`))
	if e := next(t, s); !sameGoal(e, told("x", agent.GoalReached)) {
		t.Errorf("updated: %#v", e)
	}
	s.notify("T1", "thread/goal/cleared", json.RawMessage(`{"threadId":"T1"}`))
	if e := next(t, s); !sameGoal(e, agent.GoalChanged{}) {
		t.Errorf("cleared by Codex: %#v", e)
	}

	answer := g.answer
	g.answer = func(m string, ps json.RawMessage) any {
		s.notify("T1", "thread/goal/updated", json.RawMessage(`{"goal":{"objective":"y","status":"complete"}}`))
		return answer(m, ps)
	}
	if err := s.SetGoal(t.Context(), "y"); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); !sameGoal(e, told("y", agent.GoalReached)) || len(s.events) != 0 {
		t.Errorf("the older answer won: %#v, %d more", e, len(s.events))
	}
}

// A session whose Codex takes no goals refuses them.
func TestGoalUnsupported(t *testing.T) {
	s := newTestSession(newGoalServer("").scripted)
	if err := s.SetGoal(t.Context(), "x"); !errors.Is(err, agent.ErrGoalUnsupported) || !agent.IsUndelivered(err) {
		t.Errorf("err = %v", err)
	}
	s.notify("T1", "turn/started", json.RawMessage(`{"turn":{"id":"n"}}`))
	if s.running || len(s.events) != 0 {
		t.Error("a turn began without goals")
	}
}

// A turn Codex begins by itself is one like any other: it can be steered and
// stopped, and nothing else is sent meanwhile. One of aibo's is not told so.
func TestGoalTurn(t *testing.T) {
	g := newGoalServer("active")
	s, _ := opened(t, g, agent.StartOptions{})
	s.notify("T1", "turn/started", json.RawMessage(`{"threadId":"T1","turn":{"id":"n1"}}`))
	if e := next(t, s); e != (agent.GoalTurnStarted{NativeID: "n1"}) {
		t.Fatalf("event = %#v", e)
	}
	if err := s.Send(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("send: %v", err)
	}
	s.Interrupt(t.Context())
	if c := g.called("turn/interrupt"); len(c) != 1 || string(c[0]) != `{"threadId":"T1","turnId":"n1"}` {
		t.Errorf("interrupted %s", c)
	}
	s.notify("T1", "turn/completed", json.RawMessage(`{"turn":{"id":"n1","status":"interrupted"}}`))
	next(t, s)
	if s.running {
		t.Error("still running")
	}

	if err := s.Send(t.Context(), agent.Turn{ID: "t_1", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	next(t, s) // Delivered
	s.notify("T1", "turn/started", json.RawMessage(`{"turn":{"id":"native"}}`))
	if len(s.events) != 0 {
		t.Errorf("aibo's own turn: %#v", next(t, s))
	}
}

// Let go of with its goal active, the thread is paused first.
func TestGoalRestsOnClose(t *testing.T) {
	g := newGoalServer("")
	s, _ := opened(t, g, agent.StartOptions{})
	s.SetGoal(t.Context(), "x")
	s.restGoal(t.Context())
	if g.goal["status"] != "paused" || g.goal["objective"] != "x" {
		t.Errorf("goal = %v", g.goal)
	}
	n := len(g.calls)
	s.goal = nil
	s.restGoal(t.Context())
	if len(g.calls) != n {
		t.Error("asked without a goal")
	}
}

// With an active goal the settings go to the thread at once, as its next turn
// is not aibo's; else they wait for turn/start.
func TestSetModelWithAGoal(t *testing.T) {
	g := newGoalServer("active")
	s, _ := opened(t, g, agent.StartOptions{})
	if s.ModelTiming() != agent.ModelNextTurn {
		t.Error("timing")
	}
	s.SetModel(t.Context(), "m1", "low")
	if len(g.called("thread/settings/update")) != 0 || s.model != "m1" { // paused by openGoal
		t.Error("told while no goal was active")
	}
	s.ResumeGoal(t.Context())
	if err := s.SetModel(t.Context(), "m2", "high"); err != nil {
		t.Fatal(err)
	}
	if c := g.called("thread/settings/update"); len(c) != 1 || string(c[0]) != `{"effort":"high","model":"m2","threadId":"T1"}` {
		t.Errorf("told %s", c)
	}
	if p := s.turnParams("x", nil); p["model"] != nil || s.current.model != "m2" {
		t.Errorf("then: %v, current %+v", p, s.current)
	}
}
