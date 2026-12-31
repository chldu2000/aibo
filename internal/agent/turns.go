package agent

import (
	"context"
	"errors"
)

// How a turn's input is handed to an Agent, and how the turn ends.

// EndReason is why a turn ended, as the adapter understands its Agent.
type EndReason string

const (
	// EndUnknown: the Agent did not say, said something the adapter does
	// not know, or was gone before it could. It is the zero value, so that
	// a reason left out never reads as success.
	EndUnknown EndReason = ""
	// EndCompleted: the Agent finished what it was asked.
	EndCompleted EndReason = "completed"
	// EndCanceled: the user, or aibo for them, stopped it.
	EndCanceled EndReason = "canceled"
	// EndLimited: it ran into a limit, as of tokens or of steps.
	EndLimited EndReason = "limited"
	// EndRefused: the Agent or its model refused to go on.
	EndRefused EndReason = "refused"
	// EndFailed: the Agent reported an error.
	EndFailed EndReason = "failed"
)

// UndeliveredError is an error of Session.Send or Compact with which the
// input certainly did not reach the Agent, or was turned down by it, so
// that sending it again cannot repeat it. Any other error of theirs, but
// ErrBusy, leaves that unknown. Its words are Err's.
type UndeliveredError struct{ Err error }

func (e *UndeliveredError) Error() string { return e.Err.Error() }
func (e *UndeliveredError) Unwrap() error { return e.Err }

// Undelivered marks err as an UndeliveredError; nil stays nil.
func Undelivered(err error) error {
	if err == nil {
		return nil
	}
	return &UndeliveredError{err}
}

// IsUndelivered reports whether err says the input did not get through.
func IsUndelivered(err error) bool {
	var u *UndeliveredError
	return errors.As(err, &u) || errors.Is(err, ErrBusy)
}

// Evidence is what shows that the Agent has an input.
type Evidence string

const (
	// ByResponse: it answered the request that carried the input.
	ByResponse Evidence = "response"
	// ByEcho: it repeated the input among its own events.
	ByEcho Evidence = "echo"
)

// Delivered reports that the Agent confirmed having the input of
// Turn.ID, sent or steered. It says nothing of the model having read it. An
// adapter whose Agent confirms nothing never reports it: having written the
// input to the process is not a confirmation. It can come after TurnEnded.
type Delivered struct {
	TurnID string
	// NativeID is the Agent's own ID of the turn, when it told one.
	NativeID string
	By       Evidence
	// Checkpoint names the files as they were when the Agent took the input
	// (FileRewinder), "" when it keeps none.
	Checkpoint string
}

// ErrNoTurnToSteer: no turn runs that takes input.
var ErrNoTurnToSteer = errors.New("no running turn takes input")

// Steerer is an optional Session capability: input that joins the running
// turn. Which kinds of input can, InputDeclarer says (InputSupport.Steer).
type Steerer interface {
	// Steer hands input over to join the turn that runs now, never to begin
	// one: without a turn it fails with ErrNoTurnToSteer, the input
	// undelivered. Its errors tell as Send's do whether the Agent got the
	// input. Returning nil says only that it was handed over: one of
	// Delivered, TurnStarted and SteerFailed, naming turn.ID, says what
	// became of it, unless the session ends first. It can come before Steer
	// returns.
	Steer(ctx context.Context, turn Turn) error
}

// TurnStarted reports that the input InputID, handed over with Steer, came
// too late for the turn it was meant for, which ended, and that the Agent
// begins a turn of its own with it. It confirms the input as Delivered does,
// and comes before the replies and tool calls of that turn, which ends with
// TurnEnded.
type TurnStarted struct {
	InputID string
	By      Evidence
	// Checkpoint is as Delivered's.
	Checkpoint string
}

// SteerFailed reports, after Steer returned nil, that the input InputID will
// not join a turn, when Err is an UndeliveredError, or else that nothing
// tells whether it did.
type SteerFailed struct {
	InputID string
	Err     error
}

func (Delivered) isEvent()   {}
func (TurnStarted) isEvent() {}
func (SteerFailed) isEvent() {}

// InputKind is a kind of input a turn carries.
type InputKind string

const (
	InputText    InputKind = "text"
	InputFile    InputKind = "file"    // Turn.Files
	InputImage   InputKind = "image"   // Turn.Images
	InputCommand InputKind = "command" // Turn.Command
)

// InputSupport is what an Agent can do with one kind of input, beyond
// taking it between turns. Only what was verified is set.
type InputSupport struct {
	// WhileRunning: it takes the input while a turn runs, in its own time.
	WhileRunning bool
	// Steer: the input joins the running turn.
	Steer bool
	// Priority: the input can go ahead of others, or of the work at hand.
	Priority bool
	// Acknowledged: it confirms having the input (Delivered).
	Acknowledged bool
	// IdempotentRetry: the same input sent twice under one key counts once.
	IdempotentRetry bool
}

// InputDeclarer is an optional Session capability: what the Agent, as
// connected now, supports for each kind of input. A kind left out, and a
// Session that is no InputDeclarer, supports none of it. The map is the
// caller's.
type InputDeclarer interface {
	InputSupport() map[InputKind]InputSupport
}

// ImageSupport is an optional Session capability: whether the Agent, as
// connected now, takes images (Turn.Images) at all. A Session without it
// takes them. One that does not fails a Send with images, the input
// undelivered, with ErrImagesUnsupported.
type ImageSupport interface {
	SupportsImages() bool
}
