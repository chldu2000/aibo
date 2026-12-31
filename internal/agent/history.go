package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// The errors of a HistoryProvider, besides ErrNotLoggedIn, ErrNotFound and
// ErrStartFailed. An adapter may wrap them with why; what it adds never
// quotes the history, as errors are logged.
var (
	// ErrHistoryUnsupported: the Agent, as installed, cannot do what was
	// asked (HistorySupport).
	ErrHistoryUnsupported = errors.New("the Agent does not offer this of its history")
	// ErrHistoryNotFound: the Agent has no native session of that ID.
	ErrHistoryNotFound = errors.New("the native session was not found")
	// ErrHistoryWorkspace: the native session is of another directory, or
	// does not tell which.
	ErrHistoryWorkspace = errors.New("the native session is not of this workspace")
	// ErrHistoryEmpty: the native session was read, and holds no message of
	// the user's or the Agent's.
	ErrHistoryEmpty = errors.New("the native session has no readable messages")
	// ErrHistoryInterrupted: the source broke off, or its pages do not
	// follow each other. Trying again may do.
	ErrHistoryInterrupted = errors.New("reading the native history was interrupted")
	// ErrHistoryChanging: the native session was written to while it was
	// read. Trying again once it is idle may do.
	ErrHistoryChanging = errors.New("the native session is changing")
	// ErrHistoryUnreliable: the records are damaged, or do not tell which
	// messages the conversation is made of.
	ErrHistoryUnreliable = errors.New("the native history cannot be put together reliably")
	// ErrHistoryUnsafe: the Agent asked to act, as for a permission, while
	// its history was read. The adapter refused.
	ErrHistoryUnsafe = errors.New("the Agent asked to act while its history was read")
)

// HistoryProvider is an Agent whose native sessions, also those the
// workbench did not start, can be found and read. It is optional: an Agent
// without it starts sessions all the same.
//
// None of its methods sends a prompt, gives the Agent the workbench's MCP
// server, grants a permission, runs what a history holds, or changes the
// native session. They may start a process or a connection, of their own and
// not a Session's, which has ended by the time they return, also when ctx is
// canceled. They are never called holding the workbench's lock.
type HistoryProvider interface {
	// HistorySupport tells what the Agent offers in the workspace, asking
	// it when that depends on its version. An error means it is not known
	// now, as for an Agent signed out, not that nothing is offered.
	HistorySupport(ctx context.Context, workspace string) (HistorySupport, error)
	// ListHistory returns one page of the native sessions of a workspace.
	ListHistory(ctx context.Context, q HistoryQuery) (HistoryPage, error)
	// ReadHistory reads one native session, handing its items to yield in
	// batches, oldest first, from the calling goroutine. It verifies the ID
	// and the workspace before the first batch.
	//
	// The history is whole only when the error is nil: after any error,
	// drop the batches that came. An error of yield stops the reading and
	// is returned as it is; so is ctx's.
	ReadHistory(ctx context.Context, ref HistoryRef, yield func([]HistoryItem) error) (HistoryResult, error)
}

// HistoryOf returns a as a HistoryProvider, and whether it is one.
func HistoryOf(a Agent) (HistoryProvider, bool) {
	p, ok := a.(HistoryProvider)
	return p, ok
}

// HistorySupport is what an Agent offers of its history. Each is told
// apart: an Agent may read by ID what it cannot list, or read what it cannot
// resume.
type HistorySupport struct {
	// List: ListHistory works. Archived: it can include archived sessions.
	List, Archived bool
	// Read: ReadHistory works, given an ID.
	Read bool
	// Resume: a session read can be continued (StartOptions.ResumeID).
	// Without it, one can only be imported read-only.
	Resume bool
	// ReadUnsafe says why Read is false: the Agent could replay a session,
	// but is not known to leave it unchanged.
	ReadUnsafe bool
}

// HistorySource is where a native session was found.
type HistorySource struct {
	// Agent is the Agent's Kind; for an ACP Agent, its registered ID.
	Agent Kind
	// Store names the identity space of the native IDs, only where the
	// adapter has made sure that Agents of other Kinds naming the same Store
	// mean the same session by the same ID. Empty is Agent's own space:
	// equal IDs of two Agents then prove nothing.
	Store string
	// Client is the program that made the session, in the Agent's own word,
	// as "cli"; empty when it does not tell.
	Client string
}

// HistoryCursor is where the next page starts. It is opaque, and belongs to
// the query it came from, its Cursor aside.
type HistoryCursor string

// HistoryQuery asks for a page of native sessions.
type HistoryQuery struct {
	// Workspace is the absolute path the sessions ran in.
	Workspace string
	// Archived includes archived sessions, where HistorySupport.Archived.
	Archived bool
	// Cursor is the HistoryPage.Next before; empty for the first page.
	Cursor HistoryCursor
	// Limit is about how many to return; zero leaves it to the adapter.
	Limit int
}

// HistoryPage is a page of native sessions, the most recently active first
// where the source can tell. It holds no subagents' sessions.
type HistoryPage struct {
	Sessions []HistorySession
	// Next is empty on the last page only: a page may have no sessions and
	// still be followed by others. An adapter given back the cursor it asked
	// with returns ErrHistoryInterrupted.
	Next HistoryCursor
}

// HistorySession is what a source tells of a native session.
type HistorySession struct {
	ID     string
	Source HistorySource
	// Workspace is the directory it ran in as the source tells it, empty
	// when it does not. The workbench checks it by its own rules too.
	Workspace string
	// Title is empty, and the times zero, when the source does not tell.
	Title               string
	CreatedAt, ActiveAt time.Time
	Archived            bool
	Activity            HistoryActivity
}

// HistoryActivity is whether a native session is in use elsewhere.
type HistoryActivity string

const (
	// HistoryActivityUnknown: the source does not tell.
	HistoryActivityUnknown HistoryActivity = ""
	HistoryIdle            HistoryActivity = "idle"
	// HistoryRunning: a turn is running. It can be previewed, not imported.
	HistoryRunning HistoryActivity = "running"
)

// HistoryRef names a native session to read.
type HistoryRef struct {
	// ID may be the user's typing: an adapter never takes it for a path.
	ID string
	// Workspace is the absolute path the session must have run in.
	Workspace string
}

// HistoryVersion tells two readings of a native session apart. It is
// opaque: equal versions of one session mean unchanged content, different
// ones may still hold the same. It is no message boundary.
type HistoryVersion string

// HistoryResult is what is known once a native session was read whole.
type HistoryResult struct {
	// Session is as of this reading, which may be newer than a list's.
	Session HistorySession
	// Version is never empty.
	Version HistoryVersion
}

// HistoryItemKind is what an item of a history is.
type HistoryItemKind string

const (
	HistoryUser  HistoryItemKind = "user"
	HistoryReply HistoryItemKind = "reply"
	// HistoryToolCall has Call set, HistoryToolResult Result: always two
	// items, also from a source that keeps them as one, paired by ToolID.
	// A result may come any number of batches after its call, or never.
	HistoryToolCall   HistoryItemKind = "tool_call"
	HistoryToolResult HistoryItemKind = "tool_result"
	HistoryPlan       HistoryItemKind = "plan"
	// HistoryCompaction is where the Agent compacted its context. Text is
	// its summary, if told: neither the user's words nor a reply. Whether
	// anything is missing, a HistoryGap says.
	HistoryCompaction HistoryItemKind = "compaction"
	// HistoryMissing has Gap set, and stands where something is missing.
	HistoryMissing HistoryItemKind = "missing"
)

// HistoryItem is one entry of a native history, whole: adapters join what
// their protocol sends in chunks.
type HistoryItem struct {
	Kind HistoryItemKind
	// NativeID is the source's own ID of the entry; empty when it has none.
	// Items split from one entry share it.
	NativeID string
	// StableID is set only when every reading is known to give the entry
	// the same NativeID. Without it, as for "item-1" counted per reading,
	// the ID alone identifies nothing.
	StableID bool
	// TurnID is the source's ID of the turn, if any.
	TurnID string
	// Parent is the ToolID of the subagent's call it belongs to; empty for
	// the session's own.
	Parent string
	// At is when it was written, zero when the source does not tell.
	At time.Time
	// Text is what the user or the Agent wrote. It is only ever shown: no
	// command, file mention or permission in it takes effect.
	Text string
	// Thinking is a reply's reasoning.
	Thinking string
	// CommandOutput marks a reply that an Agent command printed.
	CommandOutput bool
	Attachments   []HistoryAttachment
	Plan          []PlanItem
	Call          *HistoryCall
	Result        *HistoryOutcome
	Gap           *HistoryGap
}

// HistoryAttachment stands for an attachment, whose content is not read.
// Name is no path.
type HistoryAttachment struct {
	Name, MIME string
}

// HistoryCall is a tool call as it was made.
type HistoryCall struct {
	ToolID, Name string
	Input        json.RawMessage
	Changes      []FileChange
}

// HistoryOutcome is a tool call's result.
type HistoryOutcome struct {
	ToolID, Output    string
	IsError, Declined bool
	ExitCode          *int
	// Changes replace the call's when set.
	Changes []FileChange
}

// HistoryGap is something known to be missing from a history. A tool call
// without a result needs none.
type HistoryGap struct {
	Kind HistoryGapKind
	// Native is the source's name of the type of an entry not understood,
	// never its content.
	Native string
}

// HistoryGapKind is why something is missing.
type HistoryGapKind string

const (
	// HistoryGapCompacted: the source no longer has what came before a
	// compaction.
	HistoryGapCompacted HistoryGapKind = "compacted"
	// HistoryGapUnavailable: the source says there was more, without
	// giving it.
	HistoryGapUnavailable HistoryGapKind = "unavailable"
	// HistoryGapUnknown: an entry the adapter does not understand.
	HistoryGapUnknown HistoryGapKind = "unknown"
)
