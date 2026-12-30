package acp

import (
	"encoding/json"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// The session/update notifications of ACP v2, but its states (v2.go), tool
// calls and terminals (v2_tools.go).

// present reports whether an optional field came with a value: v2 tells one
// left out, which changes nothing, from null, which clears.
func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// block is a piece of content.
type block struct{ Type, Text string }

func (s *session) updateV2(params json.RawMessage) {
	var p struct {
		SessionID string
		Update    json.RawMessage
	}
	var tag struct{ SessionUpdate string }
	if json.Unmarshal(params, &p) != nil || json.Unmarshal(p.Update, &tag) != nil {
		s.log.Debug("ACP update not understood", "shape", agent.Shape(params))
		return
	}
	if p.SessionID != s.id {
		// A session started from this one has a conversation of its own,
		// which the timeline does not show.
		s.log.Debug("ACP update of another session", "type", tag.SessionUpdate)
		return
	}
	raw := p.Update
	switch tag.SessionUpdate {
	case "state_update":
		s.state(raw)
	case "user_message", "user_message_chunk":
		// The text is aibo's own; which work it went into is not.
		var u struct{ MessageID string }
		if json.Unmarshal(raw, &u) == nil {
			s.echoed(u.MessageID)
		}
	case "agent_message", "agent_thought":
		s.messageUpdated(raw, tag.SessionUpdate == "agent_thought")
	case "agent_message_chunk", "agent_thought_chunk":
		s.messageChunk(raw, tag.SessionUpdate == "agent_thought_chunk")
	case "tool_call_update":
		s.callUpdated(raw)
	case "tool_call_content_chunk":
		s.callChunk(raw)
	case "terminal_update":
		s.terminalUpdated(raw)
	case "terminal_output_chunk":
		s.terminalChunk(raw)
	case "plan_update":
		s.planUpdated(raw)
	case "plan_removed":
		// The plan stays in the timeline, as what was planned then.
	case "available_commands_update":
		s.tellCommands(raw)
	case "config_option_update":
		var u struct{ ConfigOptions []configOption }
		if json.Unmarshal(raw, &u) == nil {
			s.replace(s.settings(u.ConfigOptions))
			s.report()
		}
	case "usage_update":
		// null, a count no longer known, leaves the last one shown.
		var usage agent.ContextUsage
		if json.Unmarshal(raw, &usage) == nil && usage != (agent.ContextUsage{}) {
			s.emit(usage)
		}
	case "compaction_update":
		var u struct{ CompactionID, Status string }
		if json.Unmarshal(raw, &u) == nil && u.Status == "completed" && !s.v2.compacted[u.CompactionID] {
			s.v2.compacted[u.CompactionID] = true
			s.tell(agent.Compacted{Trigger: "auto"})
		}
	case "subagent_update":
		// A child's requests are answered, as nobody else will.
		var u struct{ SessionID string }
		if json.Unmarshal(raw, &u) == nil && u.SessionID != "" {
			s.v2.children[u.SessionID] = true
		}
	case "session_info_update", "compaction_summary_chunk", "replay_complete", "session_message", "session_message_chunk", "notice":
		// Nothing the timeline shows: aibo names its sessions itself, keeps
		// their history, and a notice need not be shown.
		s.log.Debug("ACP update not shown", "type", tag.SessionUpdate)
	default:
		s.log.Debug("unknown ACP session update", "shape", agent.Shape(raw), "type", tag.SessionUpdate)
	}
}

// message is a reply or a thought. One can go on while others do; all end
// with the work.
type message struct{ done bool }

// messageOf is the key of a message, and what is known of it, nil when it is
// new.
func (s *session) messageOf(id string, thought bool) (string, *message) {
	if id == "" {
		s.log.Debug("ACP message without messageId")
		return "", nil
	}
	key := "m:" + id
	if thought {
		key = "t:" + id
	}
	m := s.v2.messages[key]
	if m != nil && m.done {
		// The timeline does not change what is done.
		s.log.Debug("ACP message changed after its work")
	}
	return key, m
}

func (s *session) messageUpdated(raw json.RawMessage, thought bool) {
	var u struct {
		MessageID string
		Content   json.RawMessage
	}
	var blocks []block
	if json.Unmarshal(raw, &u) != nil || len(u.Content) > 0 && json.Unmarshal(u.Content, &blocks) != nil {
		s.log.Debug("ACP message not understood", "shape", agent.Shape(raw))
		return
	}
	if len(u.Content) == 0 {
		return // nothing of the text changes
	}
	text := s.text(blocks)
	key, m := s.messageOf(u.MessageID, thought)
	if key == "" || m != nil && m.done || m == nil && text == "" {
		return
	}
	s.said(key, text, thought, m != nil, raw)
}

func (s *session) messageChunk(raw json.RawMessage, thought bool) {
	var u struct {
		MessageID string
		Content   block
	}
	if json.Unmarshal(raw, &u) != nil {
		s.log.Debug("ACP message not understood", "shape", agent.Shape(raw))
		return
	}
	text := s.text([]block{u.Content})
	key, m := s.messageOf(u.MessageID, thought)
	if key == "" || m != nil && m.done || text == "" {
		return
	}
	s.said(key, text, thought, false, raw)
}

// said tells text of a message: all it is now (replace), or what comes next.
func (s *session) said(key, text string, thought, replace bool, raw json.RawMessage) {
	if s.v2.messages[key] == nil {
		s.v2.messages[key] = &message{}
	}
	if thought {
		s.tell(agent.ThinkingDelta{ReplyID: key, Text: text, Replace: replace})
	} else {
		s.tell(agent.ReplyDelta{ReplyID: key, Text: text, Replace: replace, Raw: raw})
	}
}

// text joins the text of blocks; the timeline shows no other content.
func (s *session) text(blocks []block) string {
	var b strings.Builder
	for _, c := range blocks {
		if c.Type != "text" {
			s.log.Debug("unsupported ACP reply content", "type", c.Type)
			continue
		}
		b.WriteString(c.Text)
	}
	return b.String()
}

// finishWork ends the messages of the work that ends as e. Those of a turn
// that was stopped, or failed, the workbench marks so.
func (s *session) finishWork(e workEnd) {
	f := s.v2
	cut := e.end.Interrupted && f.turn != nil && f.turn.where == f.epoch
	for key, m := range f.messages {
		if m.done {
			continue
		}
		m.done = true
		if !cut {
			s.tell(agent.ReplyDone{ReplyID: key})
		}
	}
	s.forgetTerminals()
}

func (s *session) planUpdated(raw json.RawMessage) {
	var u struct {
		Plan struct {
			Type, PlanID, Content string
			Entries               []struct{ Content, Status string }
		}
	}
	if json.Unmarshal(raw, &u) != nil || u.Plan.PlanID == "" {
		s.log.Debug("ACP plan not understood", "shape", agent.Shape(raw))
		return
	}
	switch p := u.Plan; p.Type {
	case "items":
		out := agent.PlanUpdated{PlanID: p.PlanID, Raw: raw}
		for _, e := range p.Entries {
			out.Items = append(out.Items, agent.PlanItem{Text: e.Content, Status: agent.PlanStatus(e.Status)})
		}
		s.tell(out)
	case "markdown":
		// A plan has steps; one in Markdown reads as a reply.
		key := "plan:" + p.PlanID
		m := s.v2.messages[key]
		if m == nil && p.Content == "" {
			return
		}
		if m != nil {
			m.done = false // later work changes it under the same ID
		}
		s.said(key, p.Content, false, m != nil, raw)
	default:
		s.log.Debug("unknown ACP plan", "type", p.Type)
	}
}

// settings are v2's options as the rest of the adapter reads v1's. A type
// other than select has no list to choose from, so aibo offers none.
func (s *session) settings(opts []configOption) []configOption {
	out := []configOption{}
	for _, o := range opts {
		if o.Type != "select" {
			s.log.Debug("ACP setting not shown", "type", o.Type)
			continue
		}
		o.ID = o.ConfigID
		out = append(out, o)
	}
	return out
}
