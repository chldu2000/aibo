package codex

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// A thread's goal (thread/goal/set, get, clear). While it is active, Codex
// begins turns for it by itself once the thread is idle; aibo asked for none
// of these, and learns of them from turn/started.
//
// A thread aibo is not watching must not work on: its goal is paused before
// aibo lets go of the thread, and before it takes one up again, as after a
// crash. TestContractGoalWireCodex checks what is relied on here.

// goalTimeout is how long Codex may take over a goal as a thread starts or
// is let go.
const goalTimeout = 10 * time.Second

// goalStates are thread/goal's statuses. One not here reads as not told.
var goalStates = map[string]agent.GoalStatus{
	"active": agent.GoalActive, "paused": agent.GoalPaused, "blocked": agent.GoalBlocked,
	"usageLimited": agent.GoalLimited, "budgetLimited": agent.GoalLimited, "complete": agent.GoalReached,
}

// goalResult is what thread/goal/set and get answer, and thread/goal/updated
// tells.
type goalResult struct {
	Goal *struct {
		Objective string `json:"objective"`
		Status    string `json:"status"`
	} `json:"goal"`
}

func (r goalResult) goal() *agent.Goal {
	if r.Goal == nil {
		return nil
	}
	return &agent.Goal{Text: r.Goal.Objective, Status: goalStates[r.Goal.Status]}
}

// goalState is what a session knows of its thread's goal, under its mu.
type goalState struct {
	goals bool        // it takes goals
	goal  *agent.Goal // as last told
	// goalTold counts what notifications told, which is newer than what an
	// answer to a call made before says.
	goalTold int
}

// KeepsGoals: a thread tells whether this Codex does (openGoal).
func (a *Agent) KeepsGoals() agent.GoalSupport {
	return agent.GoalSupport{Goals: true, Pauses: true}
}

// GoalSupport is what openGoal found.
func (s *session) GoalSupport() agent.GoalSupport {
	return agent.GoalSupport{Goals: s.goals, Pauses: s.goals}
}

// quietGoal pauses the goal of a thread, if an active one is left on it, and
// returns the goal.
func quietGoal(ctx context.Context, srv caller, thread string) (*agent.Goal, error) {
	var got goalResult
	if err := srv.call(ctx, "thread/goal/get", map[string]any{"threadId": thread}, &got); err != nil {
		return nil, err
	}
	g := got.goal()
	if g == nil || g.Status != agent.GoalActive {
		return g, nil
	}
	if err := srv.call(ctx, "thread/goal/set", map[string]any{"threadId": thread, "status": "paused"}, &got); err != nil {
		return g, err
	}
	return got.goal(), nil
}

// beforeResume pauses the goal of a thread before it is loaded, when it could
// go on at once. Codex may not know of a thread not loaded: openGoal looks
// again.
func beforeResume(ctx context.Context, srv caller, opts agent.StartOptions) {
	if opts.ResumeID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, goalTimeout)
	defer cancel()
	quietGoal(ctx, srv, opts.ResumeID)
}

// openGoal finds out whether the thread just started takes goals, and the
// one it has. A fork starts without: a goal is its original's alone. Codex
// refusing to say means that goals are off.
func (s *session) openGoal(ctx context.Context, opts agent.StartOptions) {
	if opts.ReadOnly {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, goalTimeout)
	defer cancel()
	g, err := quietGoal(ctx, s.srv, s.id)
	if err != nil && g == nil {
		s.srv.log.Info("goals are not available", "error", err.Error())
		return
	}
	if g != nil && opts.Fork != nil {
		if err := s.srv.call(ctx, "thread/goal/clear", map[string]any{"threadId": s.id}, nil); err == nil {
			g = nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.goals, s.goal = true, g
	if !s.closed {
		s.events <- agent.GoalChanged{Goal: g}
	}
}

// goalNotice follows what a notification says of the goal, and tells of a
// turn that nobody asked for. s.mu is held.
func (s *session) goalNotice(method string, params json.RawMessage) []agent.Event {
	switch method {
	case "thread/goal/updated":
		var r goalResult
		if json.Unmarshal(params, &r) != nil || r.Goal == nil {
			return nil
		}
		s.goal = r.goal()
	case "thread/goal/cleared":
		s.goal = nil
	case "turn/started":
		var p struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		// One aibo began has set running before it was asked for.
		if s.running || !s.goals || json.Unmarshal(params, &p) != nil || p.Turn.ID == "" {
			return nil
		}
		s.running, s.turn = true, p.Turn.ID
		s.interrupting, s.steerable = false, true
		return []agent.Event{agent.GoalTurnStarted{NativeID: p.Turn.ID}}
	default:
		return nil
	}
	s.goalTold++
	return []agent.Event{agent.GoalChanged{Goal: s.goal}}
}

// changeGoal calls a method that changes the goal, and tells the outcome,
// unless a notification did meanwhile.
func (s *session) changeGoal(ctx context.Context, method string, params map[string]any) error {
	s.mu.Lock()
	if s.closed || s.closing {
		s.mu.Unlock()
		return agent.Undelivered(agent.ErrClosed)
	}
	if !s.goals {
		s.mu.Unlock()
		return agent.Undelivered(agent.ErrGoalUnsupported)
	}
	told := s.goalTold
	params["threadId"] = s.id
	s.mu.Unlock()
	var r goalResult
	if err := s.srv.call(ctx, method, params, &r); err != nil {
		return err
	}
	if method != "thread/goal/clear" && r.Goal == nil {
		return errors.New(method + ": Codex did not say what the goal is now")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goalTold == told && !s.closed {
		s.goal = r.goal()
		s.events <- agent.GoalChanged{Goal: s.goal}
	}
	return nil
}

func (s *session) SetGoal(ctx context.Context, text string) error {
	return s.changeGoal(ctx, "thread/goal/set", map[string]any{"objective": text, "status": "active", "origin": "user"})
}

func (s *session) PauseGoal(ctx context.Context) error {
	return s.changeGoal(ctx, "thread/goal/set", map[string]any{"status": "paused"})
}

func (s *session) ResumeGoal(ctx context.Context) error {
	return s.changeGoal(ctx, "thread/goal/set", map[string]any{"status": "active"})
}

func (s *session) ClearGoal(ctx context.Context) error {
	return s.changeGoal(ctx, "thread/goal/clear", map[string]any{})
}

// restGoal pauses an active goal as aibo lets go of the thread.
func (s *session) restGoal(ctx context.Context) {
	s.mu.Lock()
	id, active := s.id, s.goal != nil && s.goal.Status == agent.GoalActive
	s.mu.Unlock()
	if !active {
		return
	}
	if err := s.srv.call(ctx, "thread/goal/set", map[string]any{"threadId": id, "status": "paused"}, nil); err != nil {
		s.srv.log.Warn("the goal was not paused", "error", err.Error())
	}
}

// ModelTiming: turn/start takes the settings, so they wait for the next.
func (s *session) ModelTiming() agent.ModelTiming { return agent.ModelNextTurn }

// SetModel applies a model and an effort from the next turn, as SetMode
// does; Codex then reports them (thread/settings/updated). Empty ones
// leave what the thread uses: Codex's own cannot be asked for by name.
//
// The turns Codex begins for a goal have no turn/start of aibo's: while one
// is active, the thread is told at once (thread/settings/update).
func (s *session) SetModel(ctx context.Context, model, effort string) error {
	s.mu.Lock()
	active := s.goal != nil && s.goal.Status == agent.GoalActive
	params := map[string]any{"threadId": s.id}
	s.mu.Unlock()
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	told := active && len(params) > 1
	if told {
		if err := s.srv.call(ctx, "thread/settings/update", params, nil); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current.model, s.current.effort = model, effort
	s.model, s.effort = model, effort
	if told {
		s.model, s.effort = "", ""
	}
	return nil
}
