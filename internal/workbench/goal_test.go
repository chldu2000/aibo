package workbench_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// goals are the two kinds of Agents: one that goes on turn after turn, and
// one whose goal is a turn.
var (
	pausing = agent.GoalSupport{Goals: true, Pauses: true}
	oneTurn = agent.GoalSupport{Goals: true}
)

func withGoals(t *testing.T, in agent.GoalSupport) (*bench, *script, model.Session) {
	t.Helper()
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	t.Cleanup(func() { b.Close() })
	b.fake.TakeGoals(in)
	b.fake.SetCommands([]agent.Command{{Name: "goal", Handling: agent.ByGoal, Builtin: true}}, true)
	_, s := newSession(t, b)
	return b, sc, s
}

// status waits for the goal to be in status, "none" for no goal.
func (b *bench) goalIs(t *testing.T, id string, status agent.GoalStatus) {
	t.Helper()
	b.waitFor(t, "the goal to be "+string(status), func() bool {
		g := b.Goal(id)
		if g.Changing {
			return false
		}
		if g.Goal == nil {
			return status == "none"
		}
		return g.Goal.Status == status
	})
}

func calls(b *bench) string { return strings.Join(b.fake.GoalCalls(), "|") }

func setGoal(t *testing.T, b *bench, id string) {
	t.Helper()
	if err := b.SetGoal(id, " reach it "); err != nil {
		t.Fatal(err)
	}
}

// An Agent that goes on by itself: its turns are recorded without a message
// of the user's, the session is busy until the goal is reached, and that is
// kept.
func TestGoalReached(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	if got, _ := b.Session(s.ID); got.Title != "reach it" {
		t.Errorf("title = %q", got.Title)
	}
	if err := b.SetGoal(s.ID, "another"); !errors.Is(err, workbench.ErrGoalExists) {
		t.Errorf("a second goal: %v", err)
	}
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "step"})
	sc.endTurn()
	received(t, sc, 2)
	if !b.Status(s.ID).Running {
		t.Error("not busy between the turns for a goal")
	}
	if err := b.Send(s.ID, "x"); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("a message cutting in: %v", err)
	}
	b.fake.EndGoals(agent.GoalReached)
	b.goalIs(t, s.ID, agent.GoalReached)
	sc.endTurn()
	b.idle(t, s.ID)
	turns, err := b.Turns(s.ID)
	if err != nil || len(turns) != 2 {
		t.Fatalf("turns = %+v, %v", turns, err)
	}
	ms := b.messages(t, s.ID)
	if len(ms) != 1 || ms[0].Kind != model.AgentReply || ms[0].TurnID != turns[0].ID {
		t.Errorf("messages = %+v", ms)
	}
	if err := b.ClearGoal(s.ID); err != nil {
		t.Fatal(err)
	}
	b.goalIs(t, s.ID, "none")
	if got := calls(b); got != "set reach it|clear" {
		t.Errorf("calls = %s", got)
	}
}

// Messages queued go before the goal's next turn, which goes on after them.
func TestQueueBeforeGoal(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	queueUp(t, b, s.ID, "one", "two")
	b.goalIs(t, s.ID, agent.GoalPaused)
	if g := b.Goal(s.ID); !g.Held {
		t.Error("not held for the queue")
	}
	for i := range 3 {
		sc.endTurn()
		received(t, sc, i+2)
	}
	if got, want := gotText(sc), strings.Join([]string{fake.GoalTurn, "one", "two", fake.GoalTurn}, "|"); got != want {
		t.Errorf("turns = %q, want %q", got, want)
	}
	if got := calls(b); got != "set reach it|pause|resume" {
		t.Errorf("calls = %s", got)
	}
}

// A queued turn that fails leaves the goal paused, for the user to resume.
func TestGoalRestsAfterFailedTurn(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	queueUp(t, b, s.ID, "one")
	b.goalIs(t, s.ID, agent.GoalPaused)
	sc.endTurn()
	received(t, sc, 2)
	sc.emit(agent.Failed{Message: "boom"})
	sc.endTurn()
	b.idle(t, s.ID)
	b.waitFor(t, "the hold to end", func() bool { return !b.Goal(s.ID).Held })
	if g := b.Goal(s.ID); g.Goal.Status != agent.GoalPaused {
		t.Errorf("goal = %+v", g.Goal)
	}
	if err := b.ResumeGoal(s.ID); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 3)
}

// When the Agent does not pause for the queue, the queue waits instead.
func TestGoalNotPausedForQueue(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	b.fake.FailGoals(errors.New("no"))
	queueUp(t, b, s.ID, "one")
	b.waitFor(t, "the queue to pause", func() bool { return b.Queue(s.ID).Paused == workbench.PausedGoal })
	if b.Goal(s.ID).Err == nil {
		t.Error("no reason kept")
	}
	b.fake.FailGoals(nil)
	if err := b.ResumeQueue(s.ID); err != nil {
		t.Fatal(err)
	}
	b.goalIs(t, s.ID, agent.GoalPaused)
	sc.endTurn()
	if turn, _ := received(t, sc, 2); turn.Text != "one" {
		t.Errorf("next turn = %q", turn.Text)
	}
}

// A stop pauses the goal, interrupts its turn, and nothing goes on.
func TestStopGoal(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if g := b.Goal(s.ID); g.Goal == nil || g.Goal.Status != agent.GoalPaused || g.Err != nil {
		t.Errorf("goal = %+v", g)
	}
	if turns, _ := sc.received(); len(turns) != 1 {
		t.Errorf("it went on: %d turns", len(turns))
	}
	if err := b.ResumeGoal(s.ID); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 2)
}

// Stopped while the queue runs, a goal held for it does not go on.
func TestStopWhileGoalHeld(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	queueUp(t, b, s.ID, "one")
	b.goalIs(t, s.ID, agent.GoalPaused)
	sc.endTurn()
	received(t, sc, 2)
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if g := b.Goal(s.ID); g.Held || g.Goal.Status != agent.GoalPaused {
		t.Errorf("goal = %+v", g)
	}
	if got := calls(b); got != "set reach it|pause" {
		t.Errorf("calls = %s", got)
	}
}

// A goal that cannot be paused is ended by letting go of the Agent, once it
// begins another turn after the stop.
func TestStopGoalNotPaused(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	b.fake.FailGoals(errors.New("no"))
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the Agent to be let go", func() bool { st := b.Status(s.ID); return !st.Connected && !st.Running })
	if st, g := b.Status(s.ID), b.Goal(s.ID); g.Changing || g.Err == nil || g.Goal.Status != agent.GoalUnsaid {
		t.Errorf("status = %+v, goal = %+v", st, g)
	}
}

// An approval waiting keeps the goal's turn, and the queue behind it, where
// they are; a stop ends both.
func TestGoalWaitsForApproval(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	sc.emit(agent.ToolStarted{ToolID: "t", Name: "run"}, agent.ApprovalRequested{ID: "a", ToolID: "t", Tool: "run"})
	b.waitFor(t, "the approval", func() bool { return b.Status(s.ID).Approvals == 1 })
	queueUp(t, b, s.ID, "one")
	b.goalIs(t, s.ID, agent.GoalPaused)
	if turns, _ := sc.received(); len(turns) != 1 || !b.Status(s.ID).Running {
		t.Errorf("%d turns", len(turns))
	}
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if st := b.Status(s.ID); st.Approvals != 0 {
		t.Errorf("approvals left: %d", st.Approvals)
	}
	wantQueue(t, b, s.ID, "one", workbench.PausedStopped)
}

// After a restart nothing goes on by itself: the goal is kept, unsaid, then
// as the Agent tells, and goes on when the user says so.
func TestGoalAfterRestart(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := open(t, dir, sc.respond)
	b.fake.TakeGoals(pausing)
	_, s := newSession(t, b)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	b.Close()

	sc = newScript()
	b = open(t, dir, sc.respond)
	defer b.Close()
	b.fake.TakeGoals(pausing)
	if g := b.Goal(s.ID); g.Goal == nil || g.Goal.Text != "reach it" || g.Goal.Status != agent.GoalUnsaid {
		t.Fatalf("goal = %+v", g.Goal)
	}
	if b.Status(s.ID).Running {
		t.Error("running after a restart")
	}
	if err := b.ClearGoal(s.ID); err != nil {
		t.Fatal(err)
	}
	b.goalIs(t, s.ID, "none")
	if got, _ := sc.received(); len(got) != 0 {
		t.Errorf("turns = %+v", got)
	}
}

// Where a goal is a turn, it is sent as the Agent's command, messages queue
// behind it, a stop leaves it waiting, and clearing it is a turn too.
func TestGoalAsTurn(t *testing.T) {
	b, sc, s := withGoals(t, oneTurn)
	setGoal(t, b, s.ID)
	turn, _ := received(t, sc, 1)
	if turn.Text != "reach it" || turn.Command == nil || turn.Command.Handling != agent.ByGoal {
		t.Errorf("turn = %+v", turn)
	}
	told := func(status agent.GoalStatus) agent.GoalChanged {
		return agent.GoalChanged{Goal: &agent.Goal{Text: "reach it", Status: status}}
	}
	sc.emit(told(agent.GoalActive))
	b.goalIs(t, s.ID, agent.GoalActive)
	queueUp(t, b, s.ID, "after")
	if err := b.ClearGoal(s.ID); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("clearing while it runs: %v", err)
	}
	if err := b.PauseGoal(s.ID); !errors.Is(err, agent.ErrGoalUnsupported) {
		t.Errorf("pausing: %v", err)
	}
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "after", workbench.PausedStopped)
	if err := b.ResumeGoal(s.ID); !errors.Is(err, agent.ErrGoalUnsupported) {
		t.Errorf("resuming: %v", err)
	}
	done := make(chan error, 1)
	if err := b.ClearGoalAsync(s.ID, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	if turn, _ = received(t, sc, 2); turn.Text != agent.GoalClear || turn.Command == nil {
		t.Errorf("turn = %+v", turn)
	}
	sc.emit(agent.GoalChanged{})
	sc.endTurn()
	if err := <-done; err != nil {
		t.Error(err)
	}
	b.goalIs(t, s.ID, "none")
	if got := calls(b); got != "" {
		t.Errorf("calls = %s", got)
	}
}

// "/goal" is the control's, in words too.
func TestGoalCommand(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	converse(t, b, sc, s.ID, "hi") // the commands are known from here on
	var pick *workbench.PickError
	if err := b.Send(s.ID, "/goal"); !errors.As(err, &pick) || pick.Control != agent.ByGoal {
		t.Errorf("without a goal: %v", err)
	}
	if err := b.Send(s.ID, "/goal reach it"); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 2)
	b.goalIs(t, s.ID, agent.GoalActive)
	if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "/goal clear"}); err != nil {
		t.Fatal(err)
	}
	b.goalIs(t, s.ID, "none")
	sc.endTurn()
	b.idle(t, s.ID)
	if got := calls(b); got != "set reach it|clear" {
		t.Errorf("calls = %s", got)
	}
}

// Sessions that take none say so, and what a goal belongs to stays put.
func TestGoalRefused(t *testing.T) {
	b, _, s := withGoals(t, agent.GoalSupport{})
	if err := b.SetGoal(s.ID, "x"); !errors.Is(err, agent.ErrGoalUnsupported) {
		t.Errorf("an Agent without goals: %v", err)
	}
	b.fake.TakeGoals(pausing)
	if err := b.SetGoal(s.ID, "  "); !errors.Is(err, workbench.ErrEmptyMessage) {
		t.Errorf("no words: %v", err)
	}
	if err := b.ResumeGoal(s.ID); !errors.Is(err, workbench.ErrNoGoal) {
		t.Errorf("no goal: %v", err)
	}
	b.fake.FailGoals(errors.New("no"))
	if err := b.SetGoal(s.ID, "x"); err == nil || b.Goal(s.ID).Err == nil || b.Goal(s.ID).Goal != nil {
		t.Errorf("turned down: %v, %+v", err, b.Goal(s.ID))
	}
	if b.Status(s.ID).Running {
		t.Error("running after a goal was turned down")
	}
}

// While a turn runs, a model goes to the Agent first: taken, it is kept, and
// used by what is queued; turned down, the choice before stands.
func TestSetModelWhileRunning(t *testing.T) {
	b, sc, s := withGoals(t, agent.GoalSupport{})
	b.fake.SetModelsWhileRunning(agent.ModelNextTurn)
	if err := b.Send(s.ID, "one"); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 1)
	queueUp(t, b, s.ID, "two")
	if st := b.Status(s.ID); st.ModelTiming != agent.ModelNextTurn {
		t.Errorf("timing = %v", st.ModelTiming)
	}
	b.fake.FailModels(errors.New("no such model"))
	if err := b.SetModel(s.ID, "bad", "high"); err == nil {
		t.Error("a model turned down was taken")
	}
	if got, _ := b.Session(s.ID); got.Model != "fake-model" || got.Effort != "" || b.Status(s.ID).ModelChanging {
		t.Errorf("session = %q %q", got.Model, got.Effort)
	}
	b.fake.FailModels(nil)
	if err := b.SetModel(s.ID, "m2", "high"); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Session(s.ID); got.Model != "m2" || got.Effort != "high" {
		t.Errorf("session = %q %q", got.Model, got.Effort)
	}
	sc.endTurn()
	if turn, opts := received(t, sc, 2); turn.Text != "two" || opts.Model != "m2" || opts.Effort != "high" {
		t.Errorf("the queued turn %q ran on %q %q", turn.Text, opts.Model, opts.Effort)
	}
}

// slowModels is a fake whose SetModel waits.
type slowModels struct {
	*fake.Agent
	asked, answer chan struct{}
}

type slowSession struct {
	agent.Session
	of slowModels
}

func (a slowModels) Start(ctx context.Context, o agent.StartOptions) (agent.Session, error) {
	s, err := a.Agent.Start(ctx, o)
	return slowSession{s, a}, err
}

func (s slowSession) ModelTiming() agent.ModelTiming { return agent.ModelNextTurn }

func (s slowSession) SetModel(ctx context.Context, model, effort string) error {
	s.of.asked <- struct{}{}
	<-s.of.answer
	return s.Session.SetModel(ctx, model, effort)
}

// The queue waits for a model being changed as the turn before it ends.
func TestQueueWaitsForModel(t *testing.T) {
	sc := newScript()
	f := slowModels{fake.New(sc.respond), make(chan struct{}), make(chan struct{})}
	f.SetModelsWhileRunning(agent.ModelNextTurn)
	w, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{Workbench: w, fake: f.Agent, changes: make(chan workbench.Change, 1024)}
	w.Subscribe(func(c workbench.Change) { b.changes <- c })
	defer b.Close()
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "one"); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 1)
	queueUp(t, b, s.ID, "two")
	set := make(chan error, 1)
	go func() { set <- b.SetModel(s.ID, "m2", "") }()
	<-f.asked
	if err := b.SetModel(s.ID, "m3", ""); !errors.Is(err, workbench.ErrModelChanging) {
		t.Errorf("a second change: %v", err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if turns, _ := sc.received(); len(turns) != 1 {
		t.Error("the queue went on before the model was settled")
	}
	f.answer <- struct{}{}
	if err := <-set; err != nil {
		t.Fatal(err)
	}
	if _, opts := received(t, sc, 2); opts.Model != "m2" {
		t.Errorf("the queued turn ran on %q", opts.Model)
	}
}

// A fork has none of the goal, and going back waits until it is cleared.
func TestGoalStaysWithItsContext(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	b.fake.Branch(true)
	converse(t, b, sc, s.ID, "hi", "yo")
	setGoal(t, b, s.ID)
	received(t, sc, 2)
	b.goalIs(t, s.ID, agent.GoalActive)
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if p, err := b.PreviewRollback(s.ID, 1); err != nil || !errors.Is(p.Blocked, workbench.ErrGoalOpen) {
		t.Errorf("going back: %v, %v", p.Blocked, err)
	}
	x, err := b.ForkFrom(s.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if x.Goal != nil || b.Goal(x.ID).Goal != nil {
		t.Errorf("the fork has the goal: %+v", x.Goal)
	}
}
