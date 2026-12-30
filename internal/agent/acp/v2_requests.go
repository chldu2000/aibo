package acp

import (
	"context"
	"encoding/json"

	"github.com/chldu2000/aibo/internal/agent"
)

// What an ACP v2 Agent asks: permission, and answers to forms. It can ask as
// its state says idle, for background work, and for a session it started
// from this one.

func (s *session) refuse(id json.RawMessage, code int, message string) {
	s.write(context.Background(), object{"id": id, "error": object{"code": code, "message": message}})
}

// ours reports whether a request of session is for aibo to answer.
func (s *session) ours(session string) bool {
	return session != "" && (session == s.id || s.v2 != nil && s.v2.children[session])
}

func (s *session) requested(m envelope) {
	switch m.Method {
	case "session/request_permission":
		s.permissionV2(m)
	case "elicitation/create":
		s.release()
		s.elicit(m)
	default:
		s.log.Debug("unsupported ACP request", "method", m.Method)
		s.refuse(m.ID, codeNoMethod, "method not supported")
	}
}

func (s *session) permissionV2(m envelope) {
	var p struct {
		SessionID, Title, Description string
		Subject                       struct {
			Type, Command, Cwd, ToolCallID string
			ToolCall                       json.RawMessage
		}
		Options []permissionOption
	}
	if json.Unmarshal(m.Params, &p) != nil || !s.ours(p.SessionID) {
		s.refuse(m.ID, codeInvalidParams, "unknown session or invalid parameters")
		return
	}
	child := p.SessionID != s.id
	a := agent.ApprovalRequested{Action: agent.ActionTool, Tool: p.Title, Reason: p.Description}
	switch p.Subject.Type {
	case "tool_call":
		var c *call
		a.ToolID, c = s.subject(p.Subject.ToolCall, child)
		if c == nil {
			break
		}
		if c.label() != "" {
			a.Tool = c.label()
		}
		if present(c.input) {
			a.Input = c.input
		}
		a.Paths = c.paths
		describe(&a, c.kind)
		for _, ch := range s.changes(c) {
			a.Diff += ch.Patch
		}
	case "command":
		a.Action, a.Command, a.Cwd, a.ToolID = agent.ActionCommand, p.Subject.Command, p.Subject.Cwd, p.Subject.ToolCallID
	default:
		// None, or one not known: the title says what is asked.
		s.log.Debug("ACP permission without a known subject", "type", p.Subject.Type)
	}
	if p.Title != "" && p.Title != a.Tool && p.Title != a.Command {
		// The Agent's own question, over what it adds to it.
		a.Reason = p.Title
		if p.Description != "" {
			a.Reason += "\n" + p.Description
		}
	}
	if child {
		a.ToolID = p.SessionID + "/" + a.ToolID // no call of this timeline
	}
	a.ID = a.ToolID + "/" + string(m.ID)
	var choices map[string]agent.OptionKind
	a.Options, choices = answers(p.Options)
	if s.v2.cancelling || len(choices) == 0 {
		s.answer(m.ID, "")
		return
	}
	s.mu.Lock()
	s.pending[a.ID] = permission{rpcID: m.ID, tool: a.ToolID, choices: choices}
	s.mu.Unlock()
	// It waits for the user, so what led to it cannot wait any more.
	s.release()
	s.emit(a)
}

// subject is the tool call a permission is for. Of this session, the request
// tells of it as an update does; a child's is not in the timeline.
func (s *session) subject(raw json.RawMessage, child bool) (string, *call) {
	var id struct{ ToolCallID string }
	json.Unmarshal(raw, &id)
	if !child {
		s.callUpdated(raw)
		return id.ToolCallID, s.v2.calls[id.ToolCallID]
	}
	var patch map[string]json.RawMessage
	json.Unmarshal(raw, &patch)
	c := &call{}
	field(patch, "name", &c.name)
	field(patch, "title", &c.title)
	field(patch, "kind", &c.kind)
	field(patch, "rawInput", &c.input)
	field(patch, "content", &c.content)
	return id.ToolCallID, c
}

// withdrawn takes back what the Agent asked ($/cancel_request). An ID not
// known was answered.
func (s *session) withdrawn(params json.RawMessage) {
	var p struct{ RequestID json.RawMessage }
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	s.mu.Lock()
	for id, q := range s.pending {
		if string(q.rpcID) == string(p.RequestID) {
			delete(s.pending, id)
			s.mu.Unlock()
			s.answer(q.rpcID, "")
			s.emit(agent.ApprovalExpired{ID: id})
			return
		}
	}
	for id, q := range s.forms {
		if string(q.rpcID) == string(p.RequestID) {
			delete(s.forms, id)
			s.mu.Unlock()
			s.answerForm(context.Background(), q.rpcID, agent.ElicitationResult{Action: "cancel"})
			s.emit(agent.ApprovalExpired{ID: id})
			return
		}
	}
	s.mu.Unlock()
}
