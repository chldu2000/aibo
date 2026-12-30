package model

import "time"

// Queued is a message waiting in a session's queue for the turn before it
// to end. It holds what the user composed: the mentions' paths, the
// attachments' copies and the references are fixed as it is queued.
type Queued struct {
	// ID stays the message's while it is edited, moved and sent again.
	ID string
	// State is QueuedWaiting, unless it was to join a running turn.
	State QueuedState
	// Version grows whenever the message is edited or moved: an operation
	// naming an older one was asked for by a window that had not seen that.
	Version     int
	Text        string
	Mentions    []Mention
	Attachments []Attachment
	// Refs are the IDs of the references it carries, drafts until sent.
	Refs      []string
	CreatedAt time.Time
}

// QueuedState is where a queued message is.
type QueuedState string

const (
	// QueuedWaiting: it waits for its turn.
	QueuedWaiting QueuedState = ""
	// QueuedSteering: it is being handed to the Agent to join the running
	// turn, and what became of it is not known yet. It cannot be changed, nor
	// does the queue go on.
	QueuedSteering QueuedState = "steering"
	// QueuedNotSteered: it certainly did not join. It stays until the user
	// tries again, or lets it wait for its turn.
	QueuedNotSteered QueuedState = "not_steered"
	// QueuedUnknown: whether the Agent has it cannot be told. Only the user
	// can have it sent again.
	QueuedUnknown QueuedState = "unknown"
)

// Clone copies q, sharing nothing.
func (q Queued) Clone() Queued {
	q.Mentions = append([]Mention(nil), q.Mentions...)
	q.Attachments = append([]Attachment(nil), q.Attachments...)
	q.Refs = append([]string(nil), q.Refs...)
	return q
}
