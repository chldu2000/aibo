package workbench

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// A session's goal (agent.Goal): what its Agent keeps working at by itself.
// The Agent decides whether to go on; the workbench hands the goal over,
// follows what the Agent tells of it, and keeps it apart from everything
// else that begins turns:
//
//   - The queue goes first. An Agent that pauses goals is asked to as soon as
//     messages wait, and to resume once they are through; with
//     any other, a goal is one turn, which messages wait for as for any.
//   - While a goal goes on, also between its turns, the session is busy.
//   - Nothing goes on after a stop, or a turn that did not complete.
//   - Nothing goes on by itself once aibo let go of the native session: the
//     goal then waits for the user (ResumeGoal).

// Errors of goals, which the shell words for the user.
var (
	// ErrGoalExists: a session has one goal; it is cleared, or reached, first.
	ErrGoalExists = errors.New("the session has a goal already")
	ErrNoGoal     = errors.New("the session has no goal")
	// ErrGoalOpen: the goal belongs to the context as it is now.
	ErrGoalOpen = errors.New("the goal must be cleared first")
	// ErrGoalStopped: the user stopped the session before the goal was taken.
	ErrGoalStopped = errors.New("stopped before the goal was handed over")
)

const (
	// goalTimeout is how long an Agent may take over a change of the goal, and
	// goalStopTimeout over pausing it as the user stops: the turn is
	// interrupted either way.
	goalTimeout     = 30 * time.Second
	goalStopTimeout = 5 * time.Second
	// goalGrace is how long a turn already on its way may still begin after
	// the goal rests, unless Options.GoalGrace says.
	goalGrace = 2 * time.Second
)

// goalState is what the workbench keeps of a session's goal beside
// model.Session.Goal. w.mu guards it.
type goalState struct {
	// support and timing are what the native session does with goals, and with
	// a model set while a turn runs; zero while none is connected.
	support agent.GoalSupport
	timing  agent.ModelTiming
	// changing is set while the Agent is asked to change the goal.
	changing bool
	// awaited is what the Agent changed the goal to, until it tells so among
	// its events (GoalChanged), as a turn it began before may still be told:
	// the session is not free yet. Empty when nothing is awaited. told counts
	// what it tells, asked what it had told when it was asked.
	awaited     agent.GoalStatus
	told, asked int
	// due is set while the Agent owes a turn for the goal, active with none
	// running. Codex begins one it had in hand even after telling that the
	// goal is paused: grace then runs until the session is taken as free.
	due   bool
	grace *time.Timer
	// held is set while the goal is paused for the queue only.
	held bool
	// stopped is set from when the user stops until a goal is set or resumed:
	// what the Agent begins for one meanwhile is stopped too.
	stopped bool
	// err is why the last change of the goal failed.
	err error
}

// GoalState is a session's goal, and what can be done with it.
type GoalState struct {
	Goal *agent.Goal
	// Support is what the Agent does with goals: as the native session says,
	// or while none is connected, at most.
	Support agent.GoalSupport
	// Changing is set while the Agent is asked to change it, Held while it is
	// paused only until the queue is through.
	Changing, Held bool
	// Err is why the last change failed. After a stop, the Agent may not have
	// paused the goal: clearing it is what is certain.
	Err error
}

// Goal returns a session's goal.
func (w *Workbench) Goal(id string) GoalState {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	if s == nil {
		return GoalState{}
	}
	return GoalState{Goal: s.info.Goal, Support: w.goalSupport(s), Changing: s.goal.changing, Held: s.goal.held, Err: s.goal.err}
}

// goalSupport is GoalState.Support. w.mu is held.
func (w *Workbench) goalSupport(s *session) agent.GoalSupport {
	if s.info.ReadOnly || s.info.Temporary {
		return agent.GoalSupport{}
	}
	if s.native != nil {
		return s.goal.support
	}
	if a, ok := w.agent(s.info.Agent).(agent.GoalSupporter); ok {
		return a.KeepsGoals()
	}
	return agent.GoalSupport{}
}

// connected takes note of what a native session about to be the session's
// does. native was asked before w.mu was taken (declared).
func (s *session) connected(native agent.Session, d declared) {
	s.native = native
	s.goal.support, s.goal.timing, s.goal.held = d.goals, d.timing, false
}

// declared is what a native session says it does, once it has started.
type declared struct {
	goals  agent.GoalSupport
	timing agent.ModelTiming
}

func declarations(native agent.Session) declared {
	var d declared
	if n, ok := native.(agent.GoalDeclarer); ok {
		d.goals = n.GoalSupport()
	}
	if n, ok := native.(agent.ModelTimer); ok {
		d.timing = n.ModelTiming()
	}
	return d
}

// goalGoing reports whether the Agent begins turns for the goal by itself.
// w.mu is held.
func (s *session) goalGoing() bool {
	return s.native != nil && s.goal.support.Pauses && s.info.Goal != nil && s.info.Goal.Status == agent.GoalActive
}

// keepGoal records the goal as it is now. w.mu is held.
func (w *Workbench) keepGoal(id string, s *session, g *agent.Goal) {
	if old := s.info.Goal; old == g || old != nil && g != nil && *old == *g {
		return
	}
	if err := w.st.SetGoal(id, g); err != nil {
		w.log.Warn("saving the goal", "session", id, "error", err.Error())
	}
	s.info.Goal = g
}

// goalStatus records a new status of the goal, if there is one. w.mu is held.
func (w *Workbench) goalStatus(id string, s *session, status agent.GoalStatus) {
	if s.info.Goal != nil {
		g := *s.info.Goal
		g.Status = status
		w.keepGoal(id, s, &g)
	}
}

// goalAdrift notes that the native session is gone, and with it whatever
// went on for the goal. w.mu is held.
func (w *Workbench) goalAdrift(id string, s *session) {
	s.goal.support, s.goal.timing = agent.GoalSupport{}, agent.ModelBetweenTurns
	s.goal.held, s.goal.awaited = false, ""
	s.settle()
	if s.info.Goal != nil && s.info.Goal.Status == agent.GoalActive {
		w.goalStatus(id, s, agent.GoalUnsaid)
	}
}

// openGoals takes the goals a previous run left as gone on with no longer.
func (w *Workbench) openGoals() {
	for id, s := range w.sessions {
		w.goalAdrift(id, s)
	}
}

// goalChanged follows what the Agent tells of the goal. w.mu is held.
func (w *Workbench) goalChanged(id string, s *session, g *agent.Goal) {
	s.goal.awaited = ""
	s.goal.told++
	old := s.info.Goal
	if g != nil && g.Status == agent.GoalReached && old == nil && !s.goal.changing {
		return // reached before, and dismissed (ClearGoal)
	}
	if g == nil && old == nil {
		return
	}
	if !g.Open() || g.Status == agent.GoalBlocked || g.Status == agent.GoalLimited {
		s.goal.held = false
	}
	if g == nil || old == nil || old.Status != g.Status {
		status := "none"
		if g != nil {
			status = string(g.Status)
		}
		w.log.Info("goal told", "session", id, "status", status)
	}
	w.keepGoal(id, s, g)
	w.turnDue(id, s)
	w.retire(id, s) // what waited for the goal to rest
}

// settle notes that no turn for the goal is on its way any more. w.mu is held.
func (s *session) settle() {
	s.goal.due = false
	s.endGrace()
}

func (s *session) endGrace() {
	if s.goal.grace != nil {
		s.goal.grace.Stop()
		s.goal.grace = nil
	}
}

// turnDue follows whether the Agent owes a turn for the goal, as the goal
// changed or a turn ended. w.mu is held.
func (w *Workbench) turnDue(id string, s *session) {
	switch {
	case s.running:
	case s.goalGoing():
		s.endGrace()
		s.goal.due = true
	case s.goal.due && s.goal.grace == nil:
		var t *time.Timer
		t = time.AfterFunc(w.goalGrace, func() {
			w.mu.Lock()
			if w.sessions[id] != s || w.closing || s.goal.grace != t {
				w.mu.Unlock()
				return
			}
			s.settle()
			w.retire(id, s)
			w.mu.Unlock()
			w.notify(Change{SessionID: id})
			w.advance(id)
		})
		s.goal.grace = t
	}
}

// goalTurn records a turn the Agent began for the goal, which no message of
// the user's began. w.mu is held.
func (w *Workbench) goalTurn(id string, s *session, native agent.Session, e agent.GoalTurnStarted) {
	s.settle()
	if s.running {
		w.log.Warn("the Agent began a turn for the goal in another", "session", id)
		return
	}
	if s.goal.stopped && s.goal.err != nil {
		// Stopped, and not paused: letting go of the Agent is what ends it.
		w.log.Warn("the goal went on after a stop", "session", id)
		go w.detach(id, s).Close()
		return
	}
	now := w.now()
	record := &model.Turn{ID: newID("t_"), StartedAt: now, NativeID: e.NativeID}
	s.running, s.err, s.items, s.needsLogin = true, nil, s.openItems(), false
	s.since, s.retrying, s.turn = now, nil, record.ID
	s.record, s.sentSeq, s.commandSeq = nil, 0, 0
	s.halt, s.stopped, s.handing, s.stopAsked, s.steerable = NotPaused, false, false, false, true
	if err := w.st.BeginTurn(id, *record); err != nil {
		s.err = &Failure{StepSave, err}
	} else {
		s.record = record
		if e.NativeID != "" {
			if err := w.st.SetTurnNativeID(record.ID, e.NativeID); err != nil {
				w.log.Warn("saving a turn's native ID", "session", id, "error", err.Error())
			}
		}
	}
	w.log.Info("turn begun for the goal", "session", id)
	if s.goal.stopped {
		s.stopped = true
		go func() {
			if err := native.Interrupt(context.Background()); err != nil {
				w.log.Warn("stopping a turn for the goal", "session", id, "error", err.Error())
			}
		}()
	}
}

// queueNext reports whether a message of the queue is to be sent as soon as
// the session is free. w.mu is held.
func (w *Workbench) queueNext(s *session) bool {
	if s.paused != NotPaused || s.resumeFailed != nil {
		return false
	}
	i := slices.IndexFunc(s.queue, func(q *queued) bool { return q.State == model.QueuedWaiting })
	return i >= 0 && !w.edited(s.queue[i].ID)
}

// queueWaits reports whether messages wait for turns of their own, now or
// once the queue goes on. w.mu is held.
func (s *session) queueWaits() bool {
	return slices.ContainsFunc(s.queue, func(q *queued) bool { return q.State == model.QueuedWaiting })
}

// steerGoal has the goal make way for the queue, go on after it, or rest
// after a turn that did not complete. It asks for a pause while the turn
// before still runs: the Agent begins its next turn at once. It does not wait
// for the Agent: advance is called again once that is done.
func (w *Workbench) steerGoal(id string) {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || w.closing || s.rolling || s.steering() || s.goal.changing || s.goal.awaited != "" || s.native == nil || s.info.Goal == nil {
		w.mu.Unlock()
		return
	}
	keeper, ok := s.native.(agent.GoalKeeper)
	next := w.queueNext(s)
	// A stop pauses it itself (stopGoal).
	rest := !s.running && s.halt != NotPaused && s.goal.err == nil && !s.goal.stopped
	pause := s.goalGoing() && (next || rest)
	resume := !s.running && s.goal.held && s.info.Goal.Status == agent.GoalPaused && !s.queueWaits()
	if resume && s.halt != NotPaused {
		// The last queued message did not go well: the goal waits for the user.
		s.goal.held, resume = false, false
	}
	if !ok || !pause && !resume {
		w.mu.Unlock()
		return
	}
	s.goal.changing, s.goal.asked = true, s.goal.told
	s.goal.held = pause && next
	native := s.native
	w.mu.Unlock()
	w.log.Info("goal and queue", "session", id, "pause", pause, "resume", resume)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), goalTimeout)
		defer cancel()
		if pause {
			w.goalDone(id, s, native, agent.GoalPaused, keeper.PauseGoal(ctx))
		} else {
			w.goalDone(id, s, native, agent.GoalActive, keeper.ResumeGoal(ctx))
		}
	}()
}

// goalCleared is what goalDone is told for a goal dropped.
const goalCleared agent.GoalStatus = "cleared"

// goalDone notes how a change to status went, and lets the session go on. A
// goal set going after the user stopped is paused again.
func (w *Workbench) goalDone(id string, s *session, native agent.Session, status agent.GoalStatus, err error) error {
	w.mu.Lock()
	if keeper, ok := native.(agent.GoalKeeper); ok && err == nil && status == agent.GoalActive && s.goal.stopped && s.goal.support.Pauses {
		w.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), goalStopTimeout)
		err = keeper.PauseGoal(ctx)
		cancel()
		status = agent.GoalPaused
		w.mu.Lock()
	}
	s.goal.changing, s.goal.err = false, err
	switch {
	case w.sessions[id] != s:
	case err != nil:
		w.log.Warn("goal not changed", "session", id, "to", string(status), "error", err.Error())
		if s.goal.held {
			// The queue cannot go on without cutting in on the goal.
			s.goal.held = false
			s.pause(PausedGoal)
		}
	case s.native == native && s.goal.support.Pauses:
		if s.goal.told == s.goal.asked {
			s.goal.awaited = status
		}
	}
	s.lastActive = w.now()
	w.retire(id, s)
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	w.advance(id)
	return err
}

// stopGoal keeps the goal from going on as the user stops, before the turn is
// interrupted. It waits for the Agent, but not long.
func (w *Workbench) stopGoal(id string, s *session, native agent.Session) {
	keeper, ok := native.(agent.GoalKeeper)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), goalStopTimeout)
	defer cancel()
	err := keeper.PauseGoal(ctx)
	w.mu.Lock()
	if s.native == native {
		s.goal.err = err
		if err == nil && s.goalGoing() {
			s.goal.awaited = agent.GoalPaused
		}
	}
	w.mu.Unlock()
	if err != nil {
		w.log.Warn("goal not paused by a stop", "session", id, "error", err.Error())
	}
	w.notify(Change{SessionID: id})
}
