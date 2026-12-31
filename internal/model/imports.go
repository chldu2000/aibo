package model

import (
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Import is where an imported session came from. It does not change, and
// nothing in it is needed to read the session.
type Import struct {
	Source agent.HistorySource
	// NativeID is the native session it was read from. The session is bound
	// to it only when it is among Session.NativeIDs: a snapshot is not.
	NativeID string
	// At is when it was imported.
	At time.Time
	// Title is the source's, empty when it told none, and CreatedAt and
	// ActiveAt its times, zero when it told none.
	Title               string
	CreatedAt, ActiveAt time.Time
}

// ImportNotes is what is known of a session's imported messages besides the
// messages themselves.
type ImportNotes struct {
	// Spans are the imports, the first and each later one that brought
	// messages, in order.
	Spans     []ImportSpan
	Gaps      []ImportGap
	Summaries []ImportSummary
}

// ImportSpan is the messages From..To, brought by one import at At.
type ImportSpan struct {
	From, To int
	At       time.Time
}

// ImportGap is something known to be missing after message AfterSeq (0:
// before any), or in it, when a subagent it ran misses something.
type ImportGap struct {
	AfterSeq int
	Kind     agent.HistoryGapKind
	// Native is the source's name of the type of an entry not understood.
	Native string
	At     time.Time
}

// ImportSummary is what the Agent kept of what it compacted after message
// AfterSeq: neither the user's words nor a reply.
type ImportSummary struct {
	AfterSeq int
	Text     string
}

// HistoryMark is up to where a session is known to hold its native session's
// history. The zero one is none.
type HistoryMark struct {
	// NativeID is the native session it is of. It says nothing once that is
	// no longer the session's current one.
	NativeID string
	// Boundary is the workbench's HistoryBoundary, opaque here.
	Boundary string
	// Version is the native history's at that reading.
	Version agent.HistoryVersion
	// LastSeq is the session's last message then: with later ones, the mark
	// is out of date.
	LastSeq int
}

// NativeRef names a native session to look for among the sessions' own.
type NativeRef struct {
	Source agent.HistorySource
	ID     string
	// SameStore are other Agents known to name Source.Store too, for the
	// sessions aibo began with them, of which no store is recorded.
	SameStore []agent.Kind
}

// NativeMatches are the sessions that have, or had, a native session.
type NativeMatches struct {
	// Bound is the session it certainly belongs to, the most recently active
	// if there are several; empty for none.
	Bound string
	// Suspected are sessions of other Agents with an equal native ID, which
	// proves nothing: only the user can tell.
	Suspected []string
}
