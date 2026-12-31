package workbench_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// lateTurn is a session with a goal whose first turn is on its way: release
// has it begin, whatever became of the goal.
func lateTurn(t *testing.T, grace time.Duration) (b *bench, sc *script, s model.Session, release func()) {
	t.Helper()
	sc = newScript()
	b = openWith(t, t.TempDir(), sc.respond, workbench.Options{GoalGrace: grace})
	t.Cleanup(func() { b.Close() })
	b.fake.TakeGoals(pausing)
	release = b.fake.DelayGoalTurn()
	_, s = newSession(t, b)
	setGoal(t, b, s.ID)
	b.goalIs(t, s.ID, agent.GoalActive)
	return b, sc, s, release
}

// A turn Codex had in hand begins after it told that the goal is paused: the
// queue waits for it, rather than being turned down (ErrBusy).
func TestQueueWaitsForLateGoalTurn(t *testing.T) {
	b, sc, s, release := lateTurn(t, time.Hour)
	queueUp(t, b, s.ID, "one")
	b.goalIs(t, s.ID, agent.GoalPaused)
	if turns, _ := sc.received(); len(turns) != 0 || !b.Status(s.ID).Running {
		t.Fatalf("free before the turn on its way: %d turns", len(turns))
	}
	release()
	received(t, sc, 1)
	sc.endTurn()
	received(t, sc, 2)
	sc.endTurn()
	received(t, sc, 3)
	if got, want := gotText(sc), strings.Join([]string{fake.GoalTurn, "one", fake.GoalTurn}, "|"); got != want {
		t.Errorf("turns = %q, want %q", got, want)
	}
}

// When none comes, the queue goes on after a while.
func TestQueueGoesOnWithoutLateGoalTurn(t *testing.T) {
	b, sc, s, _ := lateTurn(t, 10*time.Millisecond)
	queueUp(t, b, s.ID, "one")
	if turn, _ := received(t, sc, 1); turn.Text != "one" {
		t.Errorf("turn = %q", turn.Text)
	}
}

// Stopped, also once paused, the session stops the turn that comes late.
func TestStopLateGoalTurn(t *testing.T) {
	for _, paused := range []bool{false, true} {
		b, _, s, release := lateTurn(t, time.Hour)
		if paused {
			if err := b.PauseGoal(s.ID); err != nil {
				t.Fatal(err)
			}
			b.goalIs(t, s.ID, agent.GoalPaused)
		}
		if err := b.Stop(s.ID); err != nil {
			t.Fatal(err)
		}
		release()
		b.idle(t, s.ID)
		turns, err := b.Turns(s.ID)
		if err != nil || len(turns) != 1 || turns[0].EndedAt.IsZero() {
			t.Errorf("paused %v: turns = %+v, %v", paused, turns, err)
		}
		if g := b.Goal(s.ID); g.Goal.Status != agent.GoalPaused || g.Err != nil {
			t.Errorf("paused %v: goal = %+v", paused, g)
		}
	}
}

// While a stop waits for the Agent to pause the goal, the end of the turn does
// not ask for that again: it would leave the session changing its goal after
// the Agent was let go.
func TestStopAsksForOnePause(t *testing.T) {
	b, sc, s := withGoals(t, pausing)
	setGoal(t, b, s.ID)
	received(t, sc, 1)
	b.goalIs(t, s.ID, agent.GoalActive)
	b.fake.FailGoals(errors.New("no"))
	answer := b.fake.HoldPauses()
	stopped := make(chan error, 1)
	go func() { stopped <- b.Stop(s.ID) }()
	for deadline := time.Now().Add(time.Minute); calls(b) != "set reach it|pause"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %s", calls(b))
		}
	}
	sc.emit(agent.Failed{Message: "boom"})
	sc.endTurn()
	b.waitFor(t, "the turn to end", func() bool {
		turns, _ := b.Turns(s.ID)
		return len(turns) > 0 && !turns[0].EndedAt.IsZero()
	})
	answer()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the session to rest", func() bool { return !b.Status(s.ID).Running })
	if got := calls(b); got != "set reach it|pause" {
		t.Errorf("calls = %s", got)
	}
}
