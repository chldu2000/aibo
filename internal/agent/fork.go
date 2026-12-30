package agent

// ForkPoint is where a new native session branches off another: right
// after a turn that ended, which the Agent itself named.
type ForkPoint struct {
	// NativeID is the native session to fork, which is left as it is.
	NativeID string
	// Boundary is the TurnEnded.Boundary of the last turn to keep.
	Boundary string
}

// Forker is an Agent that can start a native session holding another's
// context up to exactly a turn (StartOptions.Fork). Start fails with
// ErrResumeFailed when it knows that the fork does not end there.
type Forker interface {
	ForksAtTurns() bool
}

// CanFork reports whether a forks its native sessions at turns.
func CanFork(a Agent) bool {
	f, ok := a.(Forker)
	return ok && f.ForksAtTurns()
}

// ReadOnlyEnforcer is an Agent whose sessions can be kept from changing
// anything (StartOptions.ReadOnly) by what runs its tools, not by what the
// model is told.
type ReadOnlyEnforcer interface {
	EnforcesReadOnly() bool
}

// CanEnforceReadOnly reports whether a runs sessions that change nothing.
func CanEnforceReadOnly(a Agent) bool {
	r, ok := a.(ReadOnlyEnforcer)
	return ok && r.EnforcesReadOnly()
}
