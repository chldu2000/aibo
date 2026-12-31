package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Claude Code's goal: "/goal <condition>" has it go on within the turn until
// a check of its own finds the condition met, and "/goal clear" drops it.
// There is no request to pause it. Interrupted, it stays, and the next
// message goes on with it.
//
// Its output says nothing of how the goal stands (2.1.358); goalEvent, which
// the program's own description names, has not been seen. A turn over without
// it leaves the goal unsaid, until the session's record says more
// (goal_record.go). TestContractGoalRecordClaude shows what there is.

// GoalSupport: this Claude Code told "/goal" among its commands.
func (s *session) GoalSupport() agent.GoalSupport { return agent.GoalSupport{Goals: s.goals} }

// KeepsGoals: a session tells whether this Claude Code does.
func (a *Agent) KeepsGoals() agent.GoalSupport { return agent.GoalSupport{Goals: true} }

// takesGoals reports whether "/goal" is among the commands told.
func takesGoals(cmds []agent.Command) bool {
	return slices.ContainsFunc(cmds, func(c agent.Command) bool { return c.Handling == agent.ByGoal })
}

// goalTrack is what the parser knows of the session's goal.
type goalTrack struct {
	goal *agent.Goal
	// told is set once Claude Code itself spoke of this goal; clearing while
	// "/goal clear" runs; worked once the model answered in the turn.
	told, clearing, worked bool
	// running is set while a turn runs.
	running bool
	// changed is set until the goal, changed by what aibo sent, is reported
	// with the next line that comes.
	changed bool
	// native is the native session, and since when the goal was set. unsaid is
	// set as a turn for it ended with nothing said, until the record was
	// looked at (verdict); completed is whether that turn completed.
	native            string
	since             time.Time
	unsaid, completed bool
}

// sending follows a message aibo sends: one that sets or clears the goal, or
// any other, with which Claude Code goes on with an interrupted one.
func (g *goalTrack) sending(turn agent.Turn) {
	g.clearing, g.worked, g.running = false, false, true
	switch {
	case turn.Command != nil && turn.Command.Handling == agent.ByGoal:
		if turn.Text == agent.GoalClear {
			g.clearing = true
			return
		}
		g.goal, g.told, g.changed = &agent.Goal{Text: turn.Text, Status: agent.GoalActive}, false, true
		g.since = time.Now().Truncate(time.Millisecond) // as the record's times are
	case g.goal != nil && g.goal.Status == agent.GoalWaiting:
		g.set(agent.GoalActive)
		g.changed = true
	}
}

func (g *goalTrack) set(status agent.GoalStatus) {
	next := *g.goal
	next.Status = status
	g.goal = &next
}

func (g *goalTrack) report() []agent.Event {
	g.changed = false
	return []agent.Event{agent.GoalChanged{Goal: g.goal}}
}

// follow adds to the events of a line what they, or a message sent before,
// say of the goal.
func (g *goalTrack) follow(evs []agent.Event) []agent.Event {
	if g.changed {
		evs = append(g.report(), evs...)
	}
	for _, e := range evs {
		switch e := e.(type) {
		case agent.ContextReset:
			*g = goalTrack{running: g.running}
		case agent.NativeSessionStarted:
			g.native = e.ID
		case agent.TurnStarted:
			g.running = true
		case agent.TurnEnded:
			return append(evs, g.turnEnded(e)...)
		}
	}
	return evs
}

// turnEnded says what the end of a turn leaves of the goal, when Claude Code
// did not.
func (g *goalTrack) turnEnded(e agent.TurnEnded) []agent.Event {
	cleared := g.clearing && e.Reason == agent.EndCompleted
	g.clearing, g.running = false, false
	switch {
	case cleared:
		g.goal = nil
	case g.goal == nil || g.goal.Status != agent.GoalActive:
		return nil
	case !g.told && !g.worked && e.Reason == agent.EndCompleted:
		// It ended without asking the model: "/goal" was turned down, as in a
		// folder not trusted, in words that show as its output.
		g.goal = nil
	case g.told:
		g.set(agent.GoalWaiting)
	default:
		g.set(agent.GoalUnsaid)
		g.unsaid, g.completed = true, e.Reason == agent.EndCompleted
	}
	return g.report()
}

// goalEvent is the type, or the subtype, of the event about the goal.
const goalEvent = "active_goal"

// goalNews reads the event about the goal: its value is null once there is
// none any more, met or cleared.
func (g *goalTrack) goalNews(raw []byte) []agent.Event {
	var e struct {
		Value *struct {
			Condition  string `json:"condition"`
			Iterations int    `json:"iterations"`
			Reason     string `json:"last_reason"`
			Met        bool   `json:"met"`
		} `json:"value"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return nil
	}
	g.told = true
	switch v := e.Value; {
	case v != nil:
		next := agent.Goal{Text: v.Condition, Status: agent.GoalWaiting, Checks: v.Iterations, Reason: v.Reason}
		if next.Text == "" && g.goal != nil {
			next.Text = g.goal.Text
		}
		switch {
		case v.Met:
			next.Status = agent.GoalReached
		case g.running:
			next.Status = agent.GoalActive
		}
		g.goal = &next
	case g.clearing:
		g.goal = nil
	case g.goal.Open():
		g.set(agent.GoalReached)
	default:
		return nil
	}
	return g.report()
}

// ModelTiming: set_model is taken while a turn runs, for the requests to the
// model still to come. TestContractModelWhileRunning checks it.
func (s *session) ModelTiming() agent.ModelTiming { return agent.ModelNextRequest }

// SetModel switches the model (set_model; "default" is Claude Code's own)
// and the effort (apply_flag_settings; null is its default), each once Claude
// Code confirmed it, then asks what it uses now (get_settings). When either
// is turned down, or not answered, the model goes back to what it was.
func (s *session) SetModel(ctx context.Context, model, effort string) error {
	s.mu.Lock()
	old := s.model
	s.mu.Unlock()
	err := s.confirmed(ctx, "model", setModelRequest(model))
	if err == nil {
		var level any
		if effort != "" {
			level = effort
		}
		err = s.confirmed(ctx, "effort", map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}})
	}
	if err != nil {
		if back := s.control("model", setModelRequest(old)); back != nil {
			s.log.Warn("the model was not put back", "error", back.Error())
		}
	} else {
		s.mu.Lock()
		s.model = model
		s.mu.Unlock()
	}
	s.control("settings", map[string]any{"subtype": "get_settings"})
	return err
}

func setModelRequest(model string) map[string]any {
	if model == "" {
		model = "default"
	}
	return map[string]any{"subtype": "set_model", "model": model}
}

// confirmed sends a control request, also while a turn runs, and returns nil
// once Claude Code said it was carried out.
func (s *session) confirmed(ctx context.Context, prefix string, request map[string]any) error {
	raw, err := s.asked(ctx, prefix, request, true)
	if err != nil {
		return err
	}
	var r struct {
		Subtype string `json:"subtype"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	if r.Subtype != "success" {
		return agent.Undelivered(fmt.Errorf("%v: %s", request["subtype"], r.Error))
	}
	return nil
}
