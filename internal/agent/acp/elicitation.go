package acp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/chldu2000/aibo/internal/agent"
)

type elicitation struct {
	rpcID     json.RawMessage
	questions []agent.Question
}

func (s *session) elicit(m envelope) {
	ctx := context.Background()
	var p struct {
		Mode, SessionID, ToolCallID, Message string
		RequestID, RequestedSchema           json.RawMessage
	}
	if json.Unmarshal(m.Params, &p) != nil || p.Mode != "form" {
		s.write(ctx, object{"id": m.ID, "error": object{"code": -32602, "message": "unsupported elicitation mode or parameters"}})
		return
	}
	if (len(p.RequestID) > 0 && string(p.RequestID) != "null") || !s.ours(p.SessionID) {
		s.answerForm(ctx, m.ID, agent.ElicitationResult{Action: "decline"})
		return
	}
	questions, err := agent.ElicitationQuestions(p.RequestedSchema)
	if err != nil {
		s.log.Warn("cannot render ACP elicitation", "schema", agent.Shape(p.RequestedSchema), "error", err)
		s.answerForm(ctx, m.ID, agent.ElicitationResult{Action: "decline"})
		return
	}
	id := "acp-form-" + string(m.ID)
	s.mu.Lock()
	// A v2 Agent can ask between turns, for what works in the background.
	cancelling, idle := s.cancelling, s.active == 0
	if s.v2 != nil {
		cancelling, idle = s.v2.cancelling, false
	}
	if s.closing || cancelling || idle {
		action := "cancel"
		if !s.closing && !cancelling {
			action = "decline"
		}
		s.mu.Unlock()
		s.answerForm(ctx, m.ID, agent.ElicitationResult{Action: action})
		return
	}
	if s.forms == nil {
		s.forms = make(map[string]elicitation)
	}
	s.forms[id] = elicitation{rpcID: m.ID, questions: questions}
	s.mu.Unlock()
	s.emit(agent.ApprovalRequested{
		ID: id, ToolID: p.ToolCallID, Action: agent.ActionQuestion, Reason: p.Message,
		Questions: agent.CloneQuestions(questions),
		Options:   []agent.ApprovalOption{{ID: "decline", Kind: agent.Deny, NoNote: true}},
	})
}

func (s *session) RespondQuestion(ctx context.Context, id string, answers map[string][]string) error {
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	f, ok := s.forms[id]
	if !ok {
		s.mu.Unlock()
		return errors.New("no such ACP elicitation pending")
	}
	content, err := agent.QuestionContent(f.questions, answers)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	delete(s.forms, id)
	s.mu.Unlock()
	return s.answerForm(ctx, f.rpcID, agent.ElicitationResult{Action: "accept", Content: &content})
}

func (s *session) answerForm(ctx context.Context, id json.RawMessage, result agent.ElicitationResult) error {
	return s.write(ctx, object{"id": id, "result": result})
}

func (s *session) cancelForms(ctx context.Context, forms map[string]elicitation) error {
	var err error
	for _, f := range forms {
		err = errors.Join(err, s.answerForm(ctx, f.rpcID, agent.ElicitationResult{Action: "cancel"}))
	}
	return err
}
