package agent

import (
	"context"
	"errors"
)

// Going back to before a turn: the context, and the files as the Agent
// itself kept them. The two are apart: an Agent can do one, both or none.

// RevertPoint is where a native session goes back to, in place.
type RevertPoint struct {
	// Before is the Agent's own ID of the first turn to drop.
	Before string
	// Keep is the TurnEnded.Boundary of the last turn that stays.
	Keep string
}

// InPlaceReverter is an Agent whose sessions are Reverters.
type InPlaceReverter interface {
	RevertsInPlace() bool
}

// CanRevert reports whether a's native sessions can go back in place.
func CanRevert(a Agent) bool {
	r, ok := a.(InPlaceReverter)
	return ok && r.RevertsInPlace()
}

// Reverter is an optional Session capability: the native session drops its
// last turns from its context, and goes on without them. It changes no file.
type Reverter interface {
	// Revert returns nil only once the Agent told that the context ends at
	// p.Keep. An UndeliveredError, or ErrBusy, says that nothing was
	// dropped; any other error leaves that unknown.
	Revert(ctx context.Context, p RevertPoint) error
}

// ErrNoCheckpoint: the Agent kept no files for the checkpoint.
var ErrNoCheckpoint = errors.New("the Agent has no checkpoint of the files")

// FileRewind is what going back to a checkpoint changes, or changed, in the
// files the Agent kept.
type FileRewind struct {
	// Files are the paths of the files that differ from the checkpoint.
	Files []string
	// Insertions and Deletions count the lines, zero when not told.
	Insertions, Deletions int
	// Skipped counts the files the Agent knows it cannot restore, which are
	// not among Files.
	Skipped int
}

// FileRewinder is an optional Session capability: putting files back as they
// were before a turn, from the Agent's own checkpoints (Delivered.Checkpoint).
// Both fail with ErrNoCheckpoint when there is none.
type FileRewinder interface {
	// PreviewFiles tells what RewindFiles would change, and changes nothing.
	PreviewFiles(ctx context.Context, checkpoint string) (FileRewind, error)
	// RewindFiles restores the files. An UndeliveredError, or ErrBusy, says
	// that none was changed; any other error leaves that unknown.
	RewindFiles(ctx context.Context, checkpoint string) (FileRewind, error)
}
