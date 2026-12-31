package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// HistoryTimeline is a native history as the messages a session keeps. It
// was only read: nothing in it waits for an answer, names a file to open, or
// can be told apart by later events of the Agent. Its slices are not to be
// changed.
type HistoryTimeline struct {
	// Messages are numbered from 1 by their place in the native history,
	// all ended. A session's own numbers are the store's to give. Their
	// times are zero where the source tells none.
	Messages []model.Message
	// Markers are the compactions, AfterSeq by the same numbers, as are
	// those of Gaps and Summaries.
	Markers []model.Marker
	// Gaps are where something is known to be missing.
	Gaps []HistoryGapAt
	// Summaries are what the Agent kept of what it compacted: neither the
	// user's words nor a reply, and so no messages.
	Summaries []HistorySummary
	// Boundary is the end of this history, to find it again in a later
	// reading (Since).
	Boundary HistoryBoundary

	points []historyPoint
}

// HistoryGapAt is something missing after message AfterSeq (0: before any),
// or, within a subagent, in the message AfterSeq that ran it.
type HistoryGapAt struct {
	AfterSeq int
	Kind     agent.HistoryGapKind
	// Native is the source's name of the type of an entry not understood.
	Native string
	At     time.Time
}

// HistorySummary is the summary of the compaction after message AfterSeq.
type HistorySummary struct {
	AfterSeq int
	Text     string
}

// LogValue keeps the conversation out of the log.
func (t HistoryTimeline) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("messages", len(t.Messages)), slog.Int("compactions", len(t.Markers)), slog.Int("gaps", len(t.Gaps)))
}

// HistoryNormalizer makes a HistoryTimeline of a native history. Its zero
// value is ready; Add is the yield of agent.HistoryProvider.ReadHistory. How
// the items are spread over batches makes no difference. It is for one
// reading, and one goroutine.
type HistoryNormalizer struct {
	top   []*historyNode
	calls map[string]*historyNode // the latest of each ToolID
	made  int                     // the calls so far, for historyNode.call

	markers   []model.Marker
	gaps      []HistoryGapAt
	summaries []HistorySummary
	points    []historyPoint
	items     int
	readable  bool
	err       error
}

// historyNode is a message being put together. Pointers to it stay good
// while others are added.
type historyNode struct {
	msg      model.Message
	children []*historyNode
	// seq is the number of the message of the timeline it is, or is within.
	seq int
	// call numbers the tool calls from 1.
	call int
}

// Add adds the next items, and keeps nothing of the batch itself. An error
// is agent.ErrHistoryUnreliable, and stays: the reading is of no use.
func (n *HistoryNormalizer) Add(batch []agent.HistoryItem) error {
	for _, it := range batch {
		if n.err != nil {
			break
		}
		n.items++
		n.err = n.add(it)
	}
	return n.err
}

// Timeline is the whole history, once ReadHistory returned without an error.
// It is agent.ErrHistoryEmpty when neither the user nor the Agent said
// anything in it.
func (n *HistoryNormalizer) Timeline() (HistoryTimeline, error) {
	if n.err != nil {
		return HistoryTimeline{}, n.err
	}
	if !n.readable {
		return HistoryTimeline{}, agent.ErrHistoryEmpty
	}
	t := HistoryTimeline{
		Markers:   append([]model.Marker(nil), n.markers...),
		Gaps:      append([]HistoryGapAt(nil), n.gaps...),
		Summaries: append([]HistorySummary(nil), n.summaries...),
		Boundary:  boundaryOf(n.points),
		points:    append([]historyPoint(nil), n.points...),
	}
	for _, node := range n.top {
		m := node.message()
		m.Seq = node.seq
		t.Messages = append(t.Messages, m)
	}
	return t, nil
}

func (h *historyNode) message() model.Message {
	m := h.msg.Clone()
	for _, c := range h.children {
		m.Children = append(m.Children, c.message())
	}
	return m
}

func (n *HistoryNormalizer) add(it agent.HistoryItem) error {
	switch {
	case it.Kind == agent.HistoryToolCall && it.Call == nil,
		it.Kind == agent.HistoryToolResult && it.Result == nil,
		it.Kind == agent.HistoryMissing && it.Gap == nil:
		return n.unreliable(it, "it has no content")
	case blankHistoryItem(it):
		// Nothing to show, and a source may leave it out the next time.
		return nil
	}
	var parent *historyNode
	if it.Parent != "" {
		parent = n.caller(it.Parent, it.At)
	}
	var about *historyNode // the tool call it is, or is the result of
	seq := 0               // the message it goes into
	after := len(n.top)
	if parent != nil {
		after = parent.seq
	}
	switch it.Kind {
	case agent.HistoryUser, agent.HistoryReply:
		kind := model.UserMessage
		if it.Kind == agent.HistoryReply {
			kind = model.AgentReply
		}
		seq = n.place(parent, model.Message{Kind: kind, State: model.Done, Text: it.Text, Thinking: it.Thinking, CommandOutput: it.CommandOutput,
			Attachments: historyAttachments(it.Attachments), CreatedAt: it.At, FinishedAt: it.At}).seq
		n.readable = n.readable || parent == nil && strings.TrimSpace(it.Text) != ""
	case agent.HistoryPlan:
		seq = n.place(parent, model.Message{Kind: model.Plan, State: model.Done, Plan: append([]agent.PlanItem(nil), it.Plan...), Text: planText(it.Plan),
			CreatedAt: it.At, FinishedAt: it.At}).seq
	case agent.HistoryToolCall:
		if open := n.calls[it.Call.ToolID]; open != nil && !open.msg.Tool.Done {
			return n.unreliable(it, "another call with its ID has no result yet")
		}
		about = n.placeCall(parent, it.Call.ToolID, it.At)
		t := about.msg.Tool
		t.Name, t.Input = it.Call.Name, historyInput(it.Call.Input)
		t.Changes = append([]agent.FileChange(nil), it.Call.Changes...)
		seq = about.seq
	case agent.HistoryToolResult:
		about = n.caller(it.Result.ToolID, it.At)
		if about.msg.Tool.Done {
			return n.unreliable(it, "its call has a result already")
		}
		about.finish(it)
		seq = about.seq
	case agent.HistoryCompaction:
		if parent != nil {
			break // of the subagent's context, not the session's
		}
		n.markers = append(n.markers, model.Marker{Kind: model.Compaction, AfterSeq: after, At: it.At})
		if it.Text != "" {
			n.summaries = append(n.summaries, HistorySummary{AfterSeq: after, Text: it.Text})
		}
	case agent.HistoryMissing:
		n.gaps = append(n.gaps, HistoryGapAt{AfterSeq: after, Kind: it.Gap.Kind, Native: it.Gap.Native, At: it.At})
	default:
		// A kind newer than this code: say so rather than drop it.
		n.gaps = append(n.gaps, HistoryGapAt{AfterSeq: after, Kind: agent.HistoryGapUnknown, Native: string(it.Kind), At: it.At})
	}
	p := historyPoint{seq: seq, messages: len(n.top), markers: len(n.markers), gaps: len(n.gaps), summaries: len(n.summaries)}
	var before historyDigest
	if len(n.points) > 0 {
		before = n.points[len(n.points)-1].digest
	}
	p.digest = digestHistoryItem(before, it, parent.number(), about.number())
	n.points = append(n.points, p)
	return nil
}

// unreliable says which item could not be placed, and never what it holds.
func (n *HistoryNormalizer) unreliable(it agent.HistoryItem, why string) error {
	return fmt.Errorf("%w: item %d (%s): %s", agent.ErrHistoryUnreliable, n.items, it.Kind, why)
}

// place adds a message to the timeline, or to the subagent's call parent.
func (n *HistoryNormalizer) place(parent *historyNode, m model.Message) *historyNode {
	node := &historyNode{msg: m}
	if parent != nil {
		node.seq = parent.seq
		parent.children = append(parent.children, node)
		return node
	}
	n.top = append(n.top, node)
	node.seq = len(n.top)
	return node
}

// placeCall adds a tool call without its result. Until that comes it counts
// as interrupted: whatever ran, does not run here.
func (n *HistoryNormalizer) placeCall(parent *historyNode, id string, at time.Time) *historyNode {
	node := n.place(parent, model.Message{Kind: model.ToolCall, State: model.Interrupted, Tool: &model.Tool{}, CreatedAt: at})
	n.made++
	node.call = n.made
	if id != "" {
		if n.calls == nil {
			n.calls = map[string]*historyNode{}
		}
		n.calls[id] = node
	}
	return node
}

// caller is the tool call id. For one the history does not have, a call
// without a name takes its place, after a gap: what belongs to it is neither
// lost nor taken for the session's own words.
func (n *HistoryNormalizer) caller(id string, at time.Time) *historyNode {
	if node := n.calls[id]; node != nil {
		return node
	}
	n.gaps = append(n.gaps, HistoryGapAt{AfterSeq: len(n.top), Kind: agent.HistoryGapUnavailable, At: at})
	return n.placeCall(nil, id, at)
}

func (h *historyNode) finish(it agent.HistoryItem) {
	t, r := h.msg.Tool, it.Result
	t.Output = r.Output
	if len(t.Output) > model.MaxToolOutput {
		t.Output, t.Truncated = strings.ToValidUTF8(t.Output[:model.MaxToolOutput], ""), true
	}
	t.IsError, t.Declined, t.Done = r.IsError, r.Declined, true
	if r.ExitCode != nil {
		code := *r.ExitCode
		t.ExitCode = &code
	}
	if len(r.Changes) > 0 {
		t.Changes = append([]agent.FileChange(nil), r.Changes...)
	}
	h.msg.State, h.msg.FinishedAt = model.Done, it.At
}

// number is the tool call's, 0 for none.
func (h *historyNode) number() int {
	if h == nil {
		return 0
	}
	return h.call
}

func blankHistoryItem(it agent.HistoryItem) bool {
	switch it.Kind {
	case agent.HistoryUser, agent.HistoryReply:
		return it.Text == "" && it.Thinking == "" && len(it.Attachments) == 0
	case agent.HistoryPlan:
		return len(it.Plan) == 0
	}
	return false
}

// unavailableFiles begins the File of an attachment that was not imported. No
// session has the ID "unavailable".
const unavailableFiles = "unavailable/"

// AttachmentUnavailable reports whether an attachment only stands for one of a
// native history, whose content aibo never had.
func AttachmentUnavailable(a model.Attachment) bool {
	return strings.HasPrefix(a.File, unavailableFiles)
}

// historyAttachments are placeholders. Their File is well-formed, as copying
// a session needs, and names nothing. Nothing of what the source tells goes
// into it.
func historyAttachments(as []agent.HistoryAttachment) []model.Attachment {
	var out []model.Attachment
	for i, a := range as {
		name := a.Name
		if name == "" {
			name = a.MIME
		}
		out = append(out, model.Attachment{Name: name, File: unavailableFiles + strconv.Itoa(i+1), MIME: a.MIME})
	}
	return out
}

// historyInput is a call's input as JSON: one that is not, as a string. The
// store could not encode the call otherwise.
func historyInput(raw json.RawMessage) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0:
		return nil
	case json.Valid(raw):
		return bytes.Clone(raw)
	}
	s, _ := json.Marshal(string(raw)) // a string always encodes
	return s
}
