package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// A batch is handed on once it has this many items, or was read from this many
// bytes.
const (
	transcriptBatch      = 64
	transcriptBatchBytes = 1 << 20
)

// hand reads the conversation's messages from f, and hands them to yield.
func (t *transcript) hand(ctx context.Context, f *os.File, log *slog.Logger, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	c := &transcriptItems{log: log, logged: map[string]bool{}, plans: map[string]bool{}}
	version := sha256.New()
	var batch []agent.HistoryItem
	size := 0
	for n, i := range t.order {
		if err := ctx.Err(); err != nil {
			return agent.HistoryResult{}, err
		}
		e := &t.entries[i]
		raw := make([]byte, e.size)
		if got, err := f.ReadAt(raw, e.off); got < len(raw) {
			if errors.Is(err, io.EOF) {
				return agent.HistoryResult{}, agent.ErrHistoryChanging
			}
			return agent.HistoryResult{}, interrupted(err)
		}
		if sha256.Sum256(raw) != e.sum {
			return agent.HistoryResult{}, agent.ErrHistoryChanging
		}
		version.Write(e.sum[:])
		items, err := c.of(e, raw, t.cut(n), e.boundary && t.summarized(n))
		if err != nil {
			return agent.HistoryResult{}, err
		}
		batch = append(batch, items...)
		size += e.size
		if len(batch) >= transcriptBatch || len(batch) > 0 && size >= transcriptBatchBytes {
			if err := yield(batch); err != nil {
				return agent.HistoryResult{}, err
			}
			batch, size = nil, 0
		}
	}
	if !c.spoken {
		return agent.HistoryResult{}, agent.ErrHistoryEmpty
	}
	if len(batch) > 0 {
		if err := yield(batch); err != nil {
			return agent.HistoryResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return agent.HistoryResult{}, err
	}
	if err := t.unchanged(f); err != nil {
		return agent.HistoryResult{}, err
	}
	// The version is the conversation's: a new title or a line about the
	// session's files does not change it.
	return agent.HistoryResult{Session: t.session, Version: agent.HistoryVersion("sha256:" + hex.EncodeToString(version.Sum(nil)))}, nil
}

// cut tells whether what came before the nth of the conversation was
// compacted, and is not in it.
func (t *transcript) cut(n int) bool {
	e := &t.entries[t.order[n]]
	return e.parent == "" && (e.boundary || e.summary)
}

// summarized tells whether a summary follows the nth, up to the next
// compaction.
func (t *transcript) summarized(n int) bool {
	for _, i := range t.order[n+1:] {
		if e := &t.entries[i]; e.summary || e.boundary {
			return e.summary
		}
	}
	return false
}

// transcriptItems turns a record's lines into the workbench's items.
type transcriptItems struct {
	log *slog.Logger
	// logged are the unknown types written to the diagnostic log, once each.
	logged map[string]bool
	// plans are the calls that were plans (TodoWrite), whose results say
	// nothing.
	plans map[string]bool
	// spoken is set once the conversation has a message.
	spoken bool
}

// quietSystem are the system lines left out: about how Claude Code ran, not
// about what was said. No sample shows them yet; one missing here is only shown
// as a gap too many.
var quietSystem = map[string]bool{
	"api_error":             true, // tried again; a failure for good is a reply
	"away_summary":          true, // its recap for the user coming back
	"informational":         true,
	"microcompact_boundary": true, // old tool results left out of the context, not of the record
	"scheduled_task_fire":   true,
	"stop_hook_summary":     true,
	"turn_duration":         true,
}

// of is the items of a line. cut says that a gap comes before it, summarized
// that a compaction's summary is yet to come.
func (c *transcriptItems) of(e *transcriptEntry, raw []byte, cut, summarized bool) ([]agent.HistoryItem, error) {
	l, err := decodeLine(raw)
	if err != nil {
		return nil, unreliable("a line is damaged")
	}
	base := agent.HistoryItem{NativeID: e.uuid, StableID: true, At: e.at}
	var out []agent.HistoryItem
	if cut {
		out = append(out, missing(base, agent.HistoryGap{Kind: agent.HistoryGapCompacted}))
	}
	switch l.Type {
	case "user", "assistant":
		_, bs, err := messageBlocks(l.Message)
		if err != nil {
			return nil, unreliable("a message is damaged")
		}
		if l.Type == "assistant" {
			return append(out, c.assistant(base, bs, raw)...), nil
		}
		return append(out, c.user(base, l, bs, raw)...), nil
	case "system":
		switch {
		case e.boundary:
			if !summarized {
				base.Kind = agent.HistoryCompaction
				out = append(out, base)
			}
		case l.Subtype == "local_command":
			if text, ok := commandOutput(l.Content); ok {
				if text != "" {
					base.Kind, base.Text, base.CommandOutput = agent.HistoryReply, text, true
					c.spoken = true
					out = append(out, base)
				}
				break
			}
			out = append(out, c.unknown(base, "system/local_command", raw))
		case quietSystem[l.Subtype]:
		default:
			out = append(out, c.unknown(base, "system/"+formatWord(l.Subtype), raw))
		}
	case "attachment":
		// What Claude Code adds to the context by itself: files mentioned,
		// reminders, hooks' output, a goal's status. A message queued during a
		// turn also comes as one. Whether it was sent is not certain, so it is
		// not taken for the user's: that something stood here is said.
		var a struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(l.Attachment, &a) != nil || a.Type == "" || a.Type == "queued_command" {
			out = append(out, c.unknown(base, "attachment/"+formatWord(a.Type), raw))
		}
	case "progress":
		// How a tool, a hook or a subagent was getting on.
	default:
		out = append(out, c.unknown(base, formatWord(l.Type), raw))
	}
	return out, nil
}

func missing(base agent.HistoryItem, gap agent.HistoryGap) agent.HistoryItem {
	base.Kind, base.Gap = agent.HistoryMissing, &gap
	return base
}

// unknown stands for something not understood, and writes its type and fields'
// names to the diagnostic log.
func (c *transcriptItems) unknown(base agent.HistoryItem, native string, raw []byte) agent.HistoryItem {
	if !c.logged[native] {
		c.logged[native] = true
		c.log.Warn("unknown history entry", "type", native, "fields", agent.Shape(raw))
	}
	return missing(base, agent.HistoryGap{Kind: agent.HistoryGapUnknown, Native: native})
}

// assistant is a reply's items: its text and thinking, up to each call.
func (c *transcriptItems) assistant(base agent.HistoryItem, bs []transcriptBlock, raw []byte) []agent.HistoryItem {
	var out []agent.HistoryItem
	var text, thinking []string
	reply := func() {
		if len(text)+len(thinking) > 0 {
			it := base
			it.Kind, it.Text, it.Thinking = agent.HistoryReply, strings.Join(text, "\n\n"), strings.Join(thinking, "\n\n")
			out = append(out, it)
			text, thinking, c.spoken = nil, nil, true
		}
	}
	for _, b := range bs {
		switch b.Type {
		case "text":
			if b.Text != "" {
				text = append(text, b.Text)
			}
		case "thinking":
			if b.Thinking != "" { // else only its signature was kept
				thinking = append(thinking, b.Thinking)
			}
		case "redacted_thinking":
			// Encrypted: there is nothing to read.
		case "tool_use":
			reply()
			c.spoken = true
			it := base
			if b.Name == "TodoWrite" {
				if items, ok := todos(b.Input); ok {
					c.plans[b.ID] = true
					it.Kind, it.Plan = agent.HistoryPlan, items
					out = append(out, it)
					continue
				}
			}
			delete(c.plans, b.ID) // a plan before may have had the same ID
			it.Kind, it.Call = agent.HistoryToolCall, &agent.HistoryCall{ToolID: b.ID, Name: b.Name, Input: b.Input}
			out = append(out, it)
		default:
			reply()
			out = append(out, c.unknown(base, "assistant/"+formatWord(b.Type), raw))
		}
	}
	reply()
	return out
}

// user is the items of a line in the user's role: what the user wrote, tools'
// results, or a compaction's summary. Only its flags tell them apart, never
// its text.
func (c *transcriptItems) user(base agent.HistoryItem, l transcriptLine, bs []transcriptBlock, raw []byte) []agent.HistoryItem {
	var out []agent.HistoryItem
	var text []string
	var files []agent.HistoryAttachment
	said := func() {
		if len(text)+len(files) > 0 && !l.IsMeta {
			it := base
			it.Kind, it.Text, it.Attachments = agent.HistoryUser, strings.Join(text, "\n\n"), files
			if l.IsCompactSummary {
				it.Kind = agent.HistoryCompaction
			} else {
				c.spoken = true
			}
			out = append(out, it)
		}
		text, files = nil, nil
	}
	results := 0
	for _, b := range bs {
		if b.Type == "tool_result" {
			results++
		}
	}
	for _, b := range bs {
		switch b.Type {
		case "text":
			if b.Text != "" {
				text = append(text, b.Text)
			}
		case "image", "document":
			name := b.Title[strings.LastIndexAny(b.Title, `/\`)+1:]
			files = append(files, agent.HistoryAttachment{Name: name, MIME: b.Source.MediaType})
		case "tool_result":
			said()
			if c.plans[b.ToolUseID] {
				continue
			}
			c.spoken = true
			it := base
			it.Kind = agent.HistoryToolResult
			it.Result = &agent.HistoryOutcome{ToolID: b.ToolUseID, Output: resultText(b.Content), IsError: b.IsError}
			// The line's toolUseResult is of its one result.
			if results == 1 && !b.IsError {
				it.Result.Changes = changes(l.ToolUseResult)
			}
			out = append(out, it)
		default:
			said()
			if !l.IsMeta {
				out = append(out, c.unknown(base, "user/"+formatWord(b.Type), raw))
			}
		}
	}
	said()
	return out
}

// commandOutput is what a local command printed, and whether content is that.
func commandOutput(content json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(content, &s) != nil {
		return "", false
	}
	s = strings.TrimSpace(s)
	i := slices.IndexFunc(commandTags, func(tag string) bool {
		return strings.HasPrefix(s, "<"+tag+">") && strings.HasSuffix(s, "</"+tag+">")
	})
	if i < 0 {
		return "", false
	}
	tag := commandTags[i]
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "<"+tag+">"), "</"+tag+">")), true
}

var commandTags = []string{"local-command-stdout", "local-command-stderr"}
