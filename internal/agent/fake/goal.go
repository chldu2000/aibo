package fake

import (
	"context"

	"github.com/chldu2000/aibo/internal/agent"
)

// GoalTurn is the text of the turns the fake begins for a goal, for
// Responders to tell them apart.
const GoalTurn = "\x00goal"

// TakeGoals sets what the fake's sessions do with goals (agent.GoalSupport);
// nothing at first. With Pauses, a session begins a turn of its own whenever
// it is idle and its goal is active (GoalTurn), as Codex does. Without, a goal
// is a turn like any other, whose Responder tells of it.
func (a *Agent) TakeGoals(in agent.GoalSupport) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goals.support = in
}

// goals is what the fake does with goals, under its mu.
type goals struct {
	support agent.GoalSupport
	fail    error
	calls   []string
	kept    *agent.Goal // of the native sessions, as one is resumed
	timing  agent.ModelTiming
	models  error
	late    chan struct{}
	hold    chan struct{}
}

// DelayGoalTurn has the next turn begun for a goal begin only once release is
// called, even if the goal is paused by then, as Codex does with one it has
// in hand.
func (a *Agent) DelayGoalTurn() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	a.goals.late = ch
	return func() { close(ch) }
}

// HoldPauses has PauseGoal answer only once release is called.
func (a *Agent) HoldPauses() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	a.goals.hold = ch
	return func() { close(ch) }
}

// FailGoals makes changing a goal fail with err; nil lets it again.
func (a *Agent) FailGoals(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goals.fail = err
}

// GoalCalls returns what was asked for of goals, in order: "set …", "pause",
// "resume" or "clear".
func (a *Agent) GoalCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.goals.calls...)
}

// EndGoals has the running sessions tell that their goals are now in status.
func (a *Agent) EndGoals(status agent.GoalStatus) {
	a.mu.Lock()
	live := append([]*session(nil), a.live...)
	a.mu.Unlock()
	for _, s := range live {
		s.changeGoal(status)
	}
}

// TellGoal has the running sessions tell that this is their goal now.
func (a *Agent) TellGoal(g *agent.Goal) {
	a.mu.Lock()
	live := append([]*session(nil), a.live...)
	a.mu.Unlock()
	for _, s := range live {
		s.tellGoal(g)
	}
}

// SetModelsWhileRunning sets when a model set in a turn is used
// (agent.ModelTimer); not at all at first.
func (a *Agent) SetModelsWhileRunning(when agent.ModelTiming) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goals.timing = when
}

// FailModels makes SetModel fail with err; nil lets it again.
func (a *Agent) FailModels(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goals.models = err
}

func (s *session) ModelTiming() agent.ModelTiming {
	s.agent.mu.Lock()
	defer s.agent.mu.Unlock()
	return s.agent.goals.timing
}

func (a *Agent) KeepsGoals() agent.GoalSupport {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.goals.support
}

func (s *session) GoalSupport() agent.GoalSupport {
	s.agent.mu.Lock()
	defer s.agent.mu.Unlock()
	return s.agent.goals.support
}

// openGoal tells the goal the session has as it starts: that of the one
// resumed, paused.
func (s *session) openGoal() {
	s.agent.mu.Lock()
	in, g := s.agent.goals.support, s.agent.goals.kept
	s.agent.mu.Unlock()
	if !in.Pauses {
		return
	}
	if s.opts.ResumeID == "" {
		g = nil
	} else if g != nil && g.Status == agent.GoalActive {
		g = &agent.Goal{Text: g.Text, Status: agent.GoalPaused}
	}
	s.goal = g
	s.events <- agent.GoalChanged{Goal: g}
}

// asked notes a call, and returns why it fails.
func (s *session) asked(call string) error {
	s.agent.mu.Lock()
	defer s.agent.mu.Unlock()
	s.agent.goals.calls = append(s.agent.goals.calls, call)
	return s.agent.goals.fail
}

func (s *session) tellGoal(g *agent.Goal) {
	s.agent.mu.Lock()
	s.agent.goals.kept = g
	s.agent.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.goal = g
	if !s.closed {
		s.events <- agent.GoalChanged{Goal: g}
	}
}

func (s *session) changeGoal(status agent.GoalStatus) {
	s.mu.Lock()
	g := s.goal
	s.mu.Unlock()
	if g != nil {
		s.tellGoal(&agent.Goal{Text: g.Text, Status: status})
	}
}

func (s *session) SetGoal(_ context.Context, text string) error {
	if err := s.asked("set " + text); err != nil {
		return err
	}
	s.tellGoal(&agent.Goal{Text: text, Status: agent.GoalActive})
	s.goOn()
	return nil
}

func (s *session) PauseGoal(context.Context) error {
	err := s.asked("pause")
	s.agent.mu.Lock()
	hold := s.agent.goals.hold
	s.agent.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if err != nil {
		return err
	}
	s.changeGoal(agent.GoalPaused)
	return nil
}

func (s *session) ResumeGoal(context.Context) error {
	if err := s.asked("resume"); err != nil {
		return err
	}
	s.changeGoal(agent.GoalActive)
	s.goOn()
	return nil
}

func (s *session) ClearGoal(context.Context) error {
	if err := s.asked("clear"); err != nil {
		return err
	}
	s.tellGoal(nil)
	return nil
}

// goOn begins a turn for an active goal, unless one runs.
func (s *session) goOn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cancel != nil || s.goal == nil || s.goal.Status != agent.GoalActive || !s.GoalSupport().Pauses {
		return
	}
	s.agent.mu.Lock()
	late := s.agent.goals.late
	s.agent.goals.late = nil
	s.agent.mu.Unlock()
	if late == nil {
		s.beginGoalTurn()
		return
	}
	go func() {
		<-late
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed && s.cancel == nil {
			s.beginGoalTurn()
		}
	}()
}

// beginGoalTurn begins a turn for the goal. s.mu is held.
func (s *session) beginGoalTurn() {
	s.events <- agent.GoalTurnStarted{}
	s.begin(agent.Turn{Text: GoalTurn}, false, "")
}
