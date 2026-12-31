package acp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// replay puts together what session/load tells of a conversation: chunks
// into whole messages, and tool calls with their results. Messages are told
// apart as those of a running turn are (update), for a history read to
// compare with one that was followed. Only the reader adds to it.
type replay struct {
	entries []*replayed
	named   map[string]*replayed // messages with a messageId
	tools   map[string]*replayedTool
	// open is the message without a messageId that chunks go on with.
	open *replayed
	// plan is the current turn's, which each update tells whole.
	plan  *replayed
	title string // from session_info_update
}

// replayed is an entry as told so far: a message's item lacks its texts,
// and that of a call or a result is made from tool in the end.
type replayed struct {
	item           agent.HistoryItem
	text, thinking strings.Builder
	tool           *replayedTool
}

type replayedTool struct {
	toolCall
	attachments []agent.HistoryAttachment
	ended       bool
}

func newReplay() *replay {
	return &replay{named: map[string]*replayed{}, tools: map[string]*replayedTool{}}
}

// damaged is the error of an update that is not as ACP says. It names the
// update's type only, as the rest is the user's.
func damaged(update string) error {
	return fmt.Errorf("%w: malformed ACP %s", agent.ErrHistoryUnreliable, update)
}

func (r *replay) add(item agent.HistoryItem) *replayed {
	e := &replayed{item: item}
	r.entries = append(r.entries, e)
	return e
}

// update takes a session/update of the session being loaded.
func (r *replay) update(raw json.RawMessage) error {
	var tag struct{ SessionUpdate string }
	if json.Unmarshal(raw, &tag) != nil || tag.SessionUpdate == "" {
		return damaged("session/update")
	}
	switch tag.SessionUpdate {
	case "user_message_chunk":
		return r.chunk(raw, agent.HistoryUser, false)
	case "agent_message_chunk":
		return r.chunk(raw, agent.HistoryReply, false)
	case "agent_thought_chunk":
		return r.chunk(raw, agent.HistoryReply, true)
	case "tool_call", "tool_call_update":
		return r.call(raw, tag.SessionUpdate == "tool_call")
	case "plan":
		var u struct {
			Entries []struct{ Content, Status string }
		}
		if json.Unmarshal(raw, &u) != nil {
			return damaged("plan")
		}
		r.open = nil
		if r.plan == nil {
			r.plan = r.add(agent.HistoryItem{Kind: agent.HistoryPlan})
		}
		r.plan.item.Plan = nil
		for _, e := range u.Entries {
			r.plan.item.Plan = append(r.plan.item.Plan, agent.PlanItem{Text: e.Content, Status: agent.PlanStatus(e.Status)})
		}
	case "session_info_update":
		var u struct{ Title string }
		if json.Unmarshal(raw, &u) == nil && u.Title != "" {
			r.title = u.Title
		}
	case "config_option_update", "current_mode_update", "available_commands_update", "usage_update":
		// The state of the connection, which is no part of the conversation.
	default:
		r.gap(agent.HistoryGapUnknown, tag.SessionUpdate)
	}
	return nil
}

// connectionState reports whether a session/update is known to tell nothing
// of the conversation (update).
func connectionState(raw json.RawMessage) bool {
	var tag struct{ SessionUpdate string }
	if json.Unmarshal(raw, &tag) != nil {
		return false
	}
	switch tag.SessionUpdate {
	case "session_info_update", "config_option_update", "current_mode_update", "available_commands_update", "usage_update":
		return true
	}
	return false
}

// gap marks that something is missing here, once for several in a row.
func (r *replay) gap(kind agent.HistoryGapKind, native string) {
	if len(native) > 64 {
		native = strings.ToValidUTF8(native[:64], "")
	}
	gap := agent.HistoryGap{Kind: kind, Native: native}
	if n := len(r.entries); n > 0 && r.entries[n-1].item.Gap != nil && *r.entries[n-1].item.Gap == gap {
		return
	}
	r.open = nil
	r.add(agent.HistoryItem{Kind: agent.HistoryMissing, Gap: &gap})
}

// content is a block of a message or a tool's output. The data of one that
// is not text is never kept.
type content struct {
	Type, Text, Name, URI, MimeType string
	Resource                        struct{ URI, MimeType string }
}

// attachment is what stands for a block that is not text; ok is false for a
// type not known.
func (c content) attachment() (a agent.HistoryAttachment, ok bool) {
	switch c.Type {
	case "image", "audio", "resource_link":
		a.Name, a.MIME = c.Name, c.MimeType
		if a.Name == "" {
			a.Name = c.URI
		}
	case "resource":
		a.Name, a.MIME = c.Resource.URI, c.Resource.MimeType
	default:
		return a, false
	}
	if strings.HasPrefix(a.Name, "data:") {
		a.Name = "" // the content itself
	}
	a.Name = a.Name[strings.LastIndexAny(a.Name, `/\`)+1:]
	return a, true
}

func (r *replay) chunk(raw json.RawMessage, kind agent.HistoryItemKind, thought bool) error {
	var u struct {
		MessageID string
		Content   content
	}
	if json.Unmarshal(raw, &u) != nil || u.Content.Type == "" {
		return damaged("message chunk")
	}
	if u.Content.Type == "text" {
		if u.Content.Text == "" {
			return nil
		}
		e := r.message(kind, u.MessageID)
		if thought {
			e.thinking.WriteString(u.Content.Text)
		} else {
			e.text.WriteString(u.Content.Text)
		}
		return nil
	}
	a, ok := u.Content.attachment()
	if !ok {
		r.gap(agent.HistoryGapUnknown, u.Content.Type)
		return nil
	}
	e := r.message(kind, u.MessageID)
	e.item.Attachments = append(e.item.Attachments, a)
	return nil
}

// message is the one a chunk is of. One with an ID goes on wherever its
// chunks come; one without goes on until another message, a call or a plan.
func (r *replay) message(kind agent.HistoryItemKind, id string) *replayed {
	key := string(kind) + ":" + id
	switch {
	case id != "":
		r.open = nil
		if e := r.named[key]; e != nil {
			return e
		}
	case r.open != nil && r.open.item.Kind == kind:
		return r.open
	}
	e := r.add(agent.HistoryItem{Kind: kind, NativeID: id})
	if id != "" {
		r.named[key] = e
	} else {
		r.open = e
	}
	if kind == agent.HistoryUser {
		r.plan = nil // another turn
	}
	return e
}

// call takes a tool_call, or an update to one, whose fields left out stay.
func (r *replay) call(raw json.RawMessage, begins bool) error {
	var u toolCall
	if json.Unmarshal(raw, &u) != nil || u.ToolCallID == "" {
		return damaged("tool call")
	}
	t := r.tools[u.ToolCallID]
	switch {
	case t == nil:
		t = &replayedTool{toolCall: toolCall{ToolCallID: u.ToolCallID}}
		r.tools[u.ToolCallID] = t
		r.open = nil
		r.add(agent.HistoryItem{Kind: agent.HistoryToolCall, NativeID: u.ToolCallID}).tool = t
	case begins && t.ended:
		// Two calls of one ID: which one a result is of cannot be told.
		return fmt.Errorf("%w: a tool call began again after its end", agent.ErrHistoryUnreliable)
	}
	if u.Title != "" {
		t.Title = u.Title
	}
	if u.Status != "" {
		t.Status = u.Status
	}
	if present(u.RawInput) {
		t.RawInput = u.RawInput
	}
	if present(u.RawOutput) {
		t.RawOutput = u.RawOutput
	}
	if u.Content != nil {
		t.Content, t.attachments = u.Content, nil
		var blocks struct{ Content []struct{ Content content } }
		if json.Unmarshal(raw, &blocks) != nil {
			return damaged("tool call")
		}
		for _, b := range blocks.Content {
			if a, ok := b.Content.attachment(); ok {
				t.attachments = append(t.attachments, a)
			}
		}
	}
	if t.finished() && !t.ended {
		t.ended = true
		r.add(agent.HistoryItem{Kind: agent.HistoryToolResult, NativeID: u.ToolCallID}).tool = t
		for _, c := range t.Content {
			switch c.Type {
			case "content":
				_, known := content{Type: c.Content.Type}.attachment()
				if !known && c.Content.Type != "text" {
					r.gap(agent.HistoryGapUnknown, c.Content.Type)
				}
			case "diff":
			case "terminal":
				// Its output was the client's to keep, which is gone.
				r.gap(agent.HistoryGapUnavailable, c.Type)
			default:
				r.gap(agent.HistoryGapUnknown, c.Type)
			}
		}
	}
	return nil
}

// history is the conversation, once it was told whole.
func (r *replay) history() ([]agent.HistoryItem, error) {
	items := make([]agent.HistoryItem, 0, len(r.entries))
	readable := false
	for _, e := range r.entries {
		item := e.item
		switch t := e.tool; item.Kind {
		case agent.HistoryUser, agent.HistoryReply:
			item.Text, item.Thinking = e.text.String(), e.thinking.String()
			readable = readable || item.Text != "" || len(item.Attachments) > 0
		case agent.HistoryToolCall:
			item.Call = &agent.HistoryCall{ToolID: t.ToolCallID, Name: t.Title, Input: t.RawInput}
			if !t.ended {
				item.Call.Changes = fileChanges(t.toolCall)
			}
		case agent.HistoryToolResult:
			output, exit := t.output()
			item.Result = &agent.HistoryOutcome{ToolID: t.ToolCallID, Output: output, ExitCode: exit,
				IsError: t.Status == "failed", Changes: fileChanges(t.toolCall)}
			item.Attachments = t.attachments
		}
		items = append(items, item)
	}
	if !readable {
		return nil, agent.ErrHistoryEmpty
	}
	return items, nil
}
