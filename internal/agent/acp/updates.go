package acp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

type toolCall struct {
	ToolCallID, Title, Kind, Status string
	RawInput, RawOutput             json.RawMessage
	Locations                       []struct{ Path string }
	Content                         []struct {
		Type, Path, NewText string
		// OldText is a diff's text before; none for a file created.
		OldText *string
		Content struct{ Type, Text string }
	}
}

func (t toolCall) finished() bool { return t.Status == "completed" || t.Status == "failed" }

// output is the text a call shows, and its exit code when told: its raw
// output's, or else its content's, or else the raw output as it is.
func (t toolCall) output() (string, *int) {
	var result struct {
		Output   string
		Metadata struct{ Exit *int }
	}
	_ = json.Unmarshal(t.RawOutput, &result)
	if result.Output == "" {
		var parts []string
		for _, c := range t.Content {
			switch c.Type {
			case "content":
				if c.Content.Text != "" {
					parts = append(parts, c.Content.Text)
				}
			case "diff":
				parts = append(parts, c.Path+"\n"+c.NewText)
			}
		}
		result.Output = strings.Join(parts, "\n")
	}
	if result.Output == "" && len(t.RawOutput) > 0 {
		result.Output = string(t.RawOutput)
	}
	return result.Output, result.Metadata.Exit
}

func (s *session) finishReply() {
	if s.reply != "" {
		s.emit(agent.ReplyDone{ReplyID: s.reply})
		s.reply, s.unnamed = "", false
	}
}

// interrupt ends a reply aibo named, before a tool call or a plan: the
// text the Agent writes after it is another reply, which shows after
// them. A reply the Agent named itself (messageId) goes on as it says.
func (s *session) interrupt() {
	s.segment++
	if s.unnamed {
		s.finishReply()
	}
}
func (s *session) update(raw json.RawMessage, active int) {
	var u struct {
		SessionUpdate, MessageID, CurrentModeID string
		Content                                 struct{ Type, Text string }
		ConfigOptions                           []configOption
		Entries                                 []struct{ Content, Status string }
	}
	// Tool content is an array; decode its own schema below.
	var tag struct{ SessionUpdate string }
	if json.Unmarshal(raw, &tag) != nil {
		return
	}
	switch tag.SessionUpdate {
	case "tool_call", "tool_call_update":
		if active != 0 {
			s.tool(raw)
		}
		return
	case "config_option_update":
		if json.Unmarshal(raw, &u) == nil {
			s.replace(u.ConfigOptions)
			s.report()
		}
		return
	case "current_mode_update":
		if json.Unmarshal(raw, &u) == nil {
			s.modeChanged(u.CurrentModeID)
		}
		return
	case "available_commands_update":
		s.tellCommands(raw)
		return
	case "usage_update":
		var usage agent.ContextUsage
		if json.Unmarshal(raw, &usage) == nil && usage != (agent.ContextUsage{}) {
			s.emit(usage)
		}
		return
	case "session_info_update", "user_message_chunk":
		// Metadata and user echoes are not timeline messages.
		return
	case "plan", "agent_message_chunk", "agent_thought_chunk":
	default:
		s.log.Debug("unknown ACP session update", "shape", agent.Shape(raw), "type", tag.SessionUpdate)
		return
	}
	if active == 0 || json.Unmarshal(raw, &u) != nil {
		return
	}
	if u.SessionUpdate == "plan" {
		s.interrupt()
		p := agent.PlanUpdated{PlanID: "plan-" + strconv.Itoa(active), Raw: raw}
		for _, e := range u.Entries {
			p.Items = append(p.Items, agent.PlanItem{Text: e.Content, Status: agent.PlanStatus(e.Status)})
		}
		s.emit(p)
		return
	}
	if u.Content.Type != "text" {
		s.log.Debug("unsupported ACP reply content", "type", u.Content.Type)
		return
	}
	// Without a messageId (optional in ACP v1, as the Cursor CLI leaves
	// it), the text between tool calls is one reply.
	id, unnamed := u.MessageID, u.MessageID == ""
	if unnamed {
		id = "turn-" + strconv.Itoa(active) + "-" + strconv.Itoa(s.segment)
	}
	if s.reply != id {
		s.finishReply()
		s.reply, s.unnamed = id, unnamed
	}
	if u.SessionUpdate == "agent_message_chunk" {
		s.emit(agent.ReplyDelta{ReplyID: id, Text: u.Content.Text, Raw: raw})
	} else {
		s.emit(agent.ThinkingDelta{ReplyID: id, Text: u.Content.Text})
	}
}
func (s *session) tool(raw json.RawMessage) {
	var t toolCall
	if json.Unmarshal(raw, &t) != nil || t.ToolCallID == "" {
		return
	}
	id := t.ToolCallID
	updated := agent.ToolUpdated{ToolID: id}
	if !s.tools[id] {
		s.tools[id] = true
		s.interrupt()
		s.emit(agent.ToolStarted{ToolID: id, Name: t.Title, Input: t.RawInput, Changes: fileChanges(t), Raw: raw})
	} else {
		updated.Name, updated.Input = t.Title, t.RawInput
	}
	output, exit := t.output()
	hasOutput := t.Content != nil || len(t.RawOutput) > 0
	finished := t.finished()
	if !finished && hasOutput {
		updated.Output = &output
	}
	if updated.Name != "" || len(updated.Input) > 0 || updated.Output != nil {
		s.emit(updated)
	}
	if !finished {
		return
	}
	s.mu.Lock()
	denied := s.declined[id]
	s.mu.Unlock()
	s.emit(agent.ToolFinished{ToolID: id, Output: output, KeepStreamedOutput: !hasOutput, ExitCode: exit, IsError: t.Status == "failed", Declined: denied, Changes: fileChanges(t), Raw: raw})
}

type permission struct {
	rpcID   json.RawMessage
	tool    string
	choices map[string]agent.OptionKind
}

type permissionOption struct{ OptionID, Kind, Name string }

// describe says what a call of kind asks for: a command, or edits.
func describe(a *agent.ApprovalRequested, kind string) {
	var input struct{ Command, Cwd string }
	_ = json.Unmarshal(a.Input, &input)
	switch kind {
	case "execute":
		a.Action, a.Command, a.Cwd = agent.ActionCommand, input.Command, input.Cwd
		if a.Command == "" {
			// The Cursor CLI asks without the input, titling the call with
			// the command in backticks.
			a.Command = a.Tool
			if t := a.Tool; len(t) > 2 && t[0] == '`' && t[len(t)-1] == '`' && !strings.Contains(t[1:len(t)-1], "`") {
				a.Command = t[1 : len(t)-1]
			}
		}
	case "edit", "delete", "move":
		a.Action = agent.ActionEdit
	}
}

// answers are the options of a permission aibo knows, and their kinds by ID.
func answers(options []permissionOption) ([]agent.ApprovalOption, map[string]agent.OptionKind) {
	var out []agent.ApprovalOption
	choices := map[string]agent.OptionKind{}
	for _, o := range options {
		var kind agent.OptionKind
		switch o.Kind {
		case "allow_once":
			kind = agent.AllowOnce
		case "allow_always":
			kind = agent.AllowAlways
		case "reject_once":
			kind = agent.Deny
		case "reject_always":
			kind = agent.DenyAlways
		default:
			continue
		}
		if o.OptionID != "" {
			out = append(out, agent.ApprovalOption{ID: o.OptionID, Kind: kind, Label: o.Name, NoNote: kind.Denies()})
			choices[o.OptionID] = kind
		}
	}
	return out, choices
}

func (s *session) permission(m envelope) {
	var p struct {
		ToolCall toolCall
		Options  []permissionOption
	}
	if json.Unmarshal(m.Params, &p) != nil {
		s.answer(m.ID, "")
		return
	}
	tc := p.ToolCall
	a := agent.ApprovalRequested{ID: tc.ToolCallID + "/" + string(m.ID), ToolID: tc.ToolCallID, Tool: tc.Title, Input: tc.RawInput, Action: agent.ActionTool}
	describe(&a, tc.Kind)
	for _, loc := range tc.Locations {
		a.Paths = append(a.Paths, loc.Path)
	}
	var choices map[string]agent.OptionKind
	a.Options, choices = answers(p.Options)
	s.mu.Lock()
	if s.cancelling || len(choices) == 0 {
		s.mu.Unlock()
		s.answer(m.ID, "")
		return
	}
	s.pending[a.ID] = permission{rpcID: m.ID, tool: tc.ToolCallID, choices: choices}
	s.mu.Unlock()
	s.emit(a)
}
func (s *session) answer(id json.RawMessage, choice string) error {
	return s.answerContext(context.Background(), id, choice)
}
func (s *session) answerContext(ctx context.Context, id json.RawMessage, choice string) error {
	outcome := object{"outcome": "cancelled"}
	if choice != "" {
		outcome = object{"outcome": "selected", "optionId": choice}
	}
	return s.write(ctx, object{"id": id, "result": object{"outcome": outcome}})
}
func (s *session) RespondApproval(ctx context.Context, id, optionID, _ string) error {
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	if f, ok := s.forms[id]; ok {
		if optionID != "decline" {
			s.mu.Unlock()
			return errors.New("unknown ACP elicitation option")
		}
		delete(s.forms, id)
		s.mu.Unlock()
		return s.answerForm(ctx, f.rpcID, agent.ElicitationResult{Action: "decline"})
	}
	p, ok := s.pending[id]
	kind, allowed := p.choices[optionID]
	if !ok || !allowed {
		s.mu.Unlock()
		return errors.New("unknown ACP permission request or option")
	}
	delete(s.pending, id)
	if kind.Denies() {
		s.declined[p.tool] = true
	}
	s.mu.Unlock()
	return s.answerContext(ctx, p.rpcID, optionID)
}
func (s *session) Interrupt(ctx context.Context) error {
	if s.v2 != nil {
		return s.interruptV2(ctx)
	}
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	if s.active == 0 {
		s.mu.Unlock()
		return nil
	}
	s.cancelling = true
	pending := s.pending
	s.pending = map[string]permission{}
	forms := s.forms
	s.forms = nil
	s.mu.Unlock()
	err := s.write(ctx, object{"method": "session/cancel", "params": object{"sessionId": s.id}})
	err = errors.Join(err, s.cancelForms(ctx, forms))
	for _, p := range pending {
		err = errors.Join(err, s.answerContext(ctx, p.rpcID, ""))
	}
	return err
}
