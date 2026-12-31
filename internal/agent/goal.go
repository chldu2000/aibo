package agent

import (
	"context"
	"errors"
)

// A goal: what an Agent keeps working at by itself, turn after turn, until
// it judges it reached. The Agent alone decides whether to go on: aibo hands
// the goal over, tells its state, and stops it.

// GoalStatus is where a goal is, as the Agent tells.
type GoalStatus string

const (
	// GoalUnsaid: the Agent has not told, as when aibo was started again.
	// It is the zero value, so that a state left out never reads as reached.
	GoalUnsaid GoalStatus = ""
	// GoalActive: the Agent works at it, or goes on with it by itself.
	GoalActive GoalStatus = "active"
	// GoalWaiting: nothing runs, but the Agent goes on with it in the next
	// turn, whatever that is for.
	GoalWaiting GoalStatus = "waiting"
	// GoalPaused: it does not go on until ResumeGoal.
	GoalPaused GoalStatus = "paused"
	// GoalBlocked: the Agent gave up going on by itself.
	GoalBlocked GoalStatus = "blocked"
	// GoalLimited: it ran into a limit, as of tokens.
	GoalLimited GoalStatus = "limited"
	// GoalReached: the Agent judged it done.
	GoalReached GoalStatus = "reached"
)

// Goal is a native session's goal. It is not changed once told, so that
// copies can share it.
type Goal struct {
	Text   string
	Status GoalStatus
	// Checks counts how often the Agent found it not reached yet, and Reason
	// is what it said the last time; zero when it does not tell.
	Checks int    `json:",omitempty"`
	Reason string `json:",omitempty"`
}

// Open reports whether there is a goal that is not reached.
func (g *Goal) Open() bool { return g != nil && g.Status != GoalReached }

// GoalChanged reports the native session's goal as it is now, nil for none.
type GoalChanged struct{ Goal *Goal }

// GoalSupport is what an Agent, as connected now, does with goals. The zero
// value is one without.
type GoalSupport struct {
	// Goals: it can be given one.
	Goals bool
	// Pauses: it pauses and resumes a goal (GoalKeeper), and begins turns for
	// one by itself (GoalTurnStarted). Without it a goal is one turn, begun and
	// cleared by the Agent command handled ByGoal: with the goal after it, or
	// the word GoalClear.
	Pauses bool
}

// GoalClear is what follows the command handled ByGoal to drop the goal.
const GoalClear = "clear"

// GoalSupporter is an Agent whose sessions can have goals. KeepsGoals is the
// most they do with them: what one does, only it tells (GoalDeclarer).
type GoalSupporter interface{ KeepsGoals() GoalSupport }

// GoalDeclarer is an optional Session capability: what it does with goals.
// It is known once Start returned, and does not change.
type GoalDeclarer interface{ GoalSupport() GoalSupport }

// GoalKeeper is an optional Session capability, for one whose GoalSupport
// says Pauses. Each returns once the Agent confirmed it, and GoalChanged
// tells the outcome. An UndeliveredError says that nothing changed.
type GoalKeeper interface {
	// SetGoal gives the session a goal, in place of any it had. The Agent
	// begins to work at it by itself.
	SetGoal(ctx context.Context, text string) error
	// PauseGoal has the Agent begin no further turn for the goal. The one
	// running goes on.
	PauseGoal(ctx context.Context) error
	ResumeGoal(ctx context.Context) error
	// ClearGoal drops the goal. The turn running goes on.
	ClearGoal(ctx context.Context) error
}

// GoalTurnStarted reports a turn the Agent began by itself, for its goal. It
// comes before the replies and tool calls of the turn, which ends with
// TurnEnded.
type GoalTurnStarted struct{ NativeID string }

// ErrGoalUnsupported: the Agent, as connected now, takes no goals.
var ErrGoalUnsupported = errors.New("the Agent does not take goals")

func (GoalChanged) isEvent()     {}
func (GoalTurnStarted) isEvent() {}

// ModelTiming is when a model set while a turn runs is used.
type ModelTiming int

const (
	// ModelBetweenTurns: it cannot be set while a turn runs.
	ModelBetweenTurns ModelTiming = iota
	// ModelNextTurn: from the next turn on.
	ModelNextTurn
	// ModelNextRequest: from the Agent's next request to its model on, also
	// within the turn.
	ModelNextRequest
)

// ModelTimer is an optional Session capability: SetModel also works while a
// turn runs. A Session without it is ModelBetweenTurns.
type ModelTimer interface{ ModelTiming() ModelTiming }
