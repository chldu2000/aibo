package model

import "github.com/chldu2000/aibo/internal/agent"

// OriginKind is how a session came out of another.
type OriginKind string

const (
	// Forked sessions continue another's history from the end of a turn.
	Forked OriginKind = "fork"
	// Side sessions ask about another session, given a reference to it.
	Side OriginKind = "side"
)

// Origin is the session another came out of, which may since have been
// deleted: Title and Agent are as they were then.
type Origin struct {
	Kind      OriginKind `json:"kind"`
	SessionID string     `json:"session"`
	Title     string     `json:"title,omitempty"`
	Agent     agent.Kind `json:"agent,omitempty"`
	// Seq is the last message taken from it: a fork's messages up to Seq
	// are copies. Zero when there are none.
	Seq int `json:"seq,omitempty"`
	// NativeID and Boundary are where the fork's first native session
	// branches off (agent.ForkPoint). Empty for a fork from before the
	// first turn, which starts from an empty context, and for side sessions.
	NativeID string `json:"native,omitempty"`
	Boundary string `json:"boundary,omitempty"`
}

// ForkPoint is where the session's next native session branches off
// another, nil when it does not: a fork has had one, or never needs one.
func (s Session) ForkPoint() *agent.ForkPoint {
	if s.NextFork != nil && s.NativeID() == "" {
		p := *s.NextFork
		return &p
	}
	if o := s.Origin; o != nil && len(s.NativeIDs) == 0 && o.NativeID != "" {
		return &agent.ForkPoint{NativeID: o.NativeID, Boundary: o.Boundary}
	}
	return nil
}
