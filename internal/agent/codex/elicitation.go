package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/chldu2000/aibo/internal/agent"
)

// prepareForm replaces the schema with questions before handing the
// approval to the workbench. s.mu is held.
func (s *session) prepareForm(a *agent.ApprovalRequested, k *ask) string {
	if s.closing || s.interrupting {
		return "cancel"
	}
	questions, err := agent.ElicitationQuestions(a.Input)
	if err != nil {
		s.srv.log.Warn("cannot render Codex elicitation", "schema", agent.Shape(a.Input), "error", err)
		return "decline"
	}
	k.questions = questions
	a.Questions = agent.CloneQuestions(questions)
	a.Input = nil
	return ""
}

func (s *session) RespondQuestion(_ context.Context, id string, answers map[string][]string) error {
	s.mu.Lock()
	k, ok := s.asks[id]
	if !ok || (!k.form && k.method != askUserInput) {
		s.mu.Unlock()
		return errors.New("no such Codex question pending")
	}
	result, err := k.questionResult(answers)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	delete(s.asks, id)
	s.mu.Unlock()
	return s.sendAnswer(k.rpcID, result)
}

func (k ask) questionResult(answers map[string][]string) (any, error) {
	if k.method == askUserInput {
		return k.userInputResult(answers)
	}
	content, err := agent.QuestionContent(k.questions, answers)
	if err != nil {
		return nil, err
	}
	return agent.ElicitationResult{Action: "accept", Content: &content}, nil
}

// takeForms removes pending forms for cancellation. s.mu is held.
func (s *session) takeForms() []json.RawMessage {
	var forms []json.RawMessage
	for id, k := range s.asks {
		if k.form {
			forms = append(forms, k.rpcID)
			delete(s.asks, id)
		}
	}
	return forms
}

func (s *session) cancelForms(forms []json.RawMessage) error {
	var err error
	for _, id := range forms {
		err = errors.Join(err, s.sendAnswer(id, agent.ElicitationResult{Action: "cancel"}))
	}
	return err
}

func (s *session) sendAnswer(id json.RawMessage, result any) error {
	return s.srv.send(map[string]any{"id": id, "result": result})
}
