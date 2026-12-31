package model

import (
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Turn is one turn of a session, which its messages name (Message.TurnID).
// Turns from before they were kept have none.
type Turn struct {
	ID string
	// NativeID is the Agent's own ID of it, when the Agent told one.
	NativeID  string
	StartedAt time.Time
	// EndedAt is zero while it runs. Reason is then why it ended, and
	// Native the Agent's own word for that. A turn whose message is sent
	// again (Retry) goes on, and keeps only its last end.
	EndedAt time.Time
	Reason  agent.EndReason
	Native  string
	// NativeSession is the native session it ran in, and Boundary where it
	// ended there (agent.TurnEnded.Boundary): both set, a fork can end
	// there. A copy in a forked session keeps those of the original.
	NativeSession, Boundary string
	// Checkpoint names the files as the Agent kept them when the turn first
	// began (agent.Delivered.Checkpoint), in the native session
	// CheckpointSession; empty when it kept none.
	Checkpoint, CheckpointSession string
}

// Succeeded reports whether the turn ended with its work done: the only
// end after which something else may be sent without asking the user.
func (t Turn) Succeeded() bool {
	return !t.EndedAt.IsZero() && t.Reason == agent.EndCompleted
}

// DeliveryState is how far a user message got on its way to the Agent.
type DeliveryState string

const (
	// NotTracked: the message is from before deliveries were kept.
	NotTracked DeliveryState = ""
	// Submitting: it is being handed to the native session.
	Submitting DeliveryState = "submitting"
	// Submitted: it was written to the Agent, which has not confirmed it.
	// Many Agents never do.
	Submitted DeliveryState = "submitted"
	// Accepted: the Agent confirmed having it (Message.DeliveryBy), not
	// that the model read it.
	Accepted DeliveryState = "accepted"
	// DeliveryFailed: it certainly did not get through, and can be sent
	// again.
	DeliveryFailed DeliveryState = "failed"
	// DeliveryUnknown: whether the Agent has it cannot be told. It must
	// not be sent again without the user's word.
	DeliveryUnknown DeliveryState = "unknown"
)

// Follows reports whether a message can go from the state d to next
// within one sending. News come in any order: what is known for certain
// is not undone by what is known less well.
func (d DeliveryState) Follows(next DeliveryState) bool {
	switch next {
	case Submitted:
		return d == Submitting
	case Accepted:
		return d != Accepted
	case DeliveryFailed:
		return d != Accepted && d != DeliveryFailed
	case DeliveryUnknown:
		return d == Submitting || d == Submitted
	}
	return false
}

// TurnGroups numbers the turn each message belongs to, from 0 in the order
// they begin. Messages of one TurnID are one turn, however many the user
// sent in it. Those without one, from before turns were kept, begin a turn
// at each user message; any other goes with the message before it.
func TurnGroups(msgs []Message) []int {
	groups := make([]int, len(msgs))
	byID := map[string]int{}
	next := 0
	for i, m := range msgs {
		if m.TurnID != "" {
			g, ok := byID[m.TurnID]
			if !ok {
				g, next = next, next+1
				byID[m.TurnID] = g
			}
			groups[i] = g
			continue
		}
		if i > 0 && m.Kind != UserMessage {
			groups[i] = groups[i-1]
			continue
		}
		groups[i], next = next, next+1
	}
	return groups
}
