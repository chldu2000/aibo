package codex

import (
	"encoding/json"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
)

const askUserInput = "item/tool/requestUserInput"

type userInputRequest struct {
	ItemID    string `json:"itemId"`
	TurnID    string `json:"turnId"`
	Questions []struct {
		ID      string `json:"id"`
		Header  string `json:"header"`
		Text    string `json:"question"`
		Other   bool   `json:"isOther"`
		Secret  bool   `json:"isSecret"`
		Options []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

func (p userInputRequest) approval(id string) agent.ApprovalRequested {
	a := agent.ApprovalRequested{
		ID: id, ToolID: p.ItemID, Action: agent.ActionQuestion,
		Options: []agent.ApprovalOption{{ID: "decline", Kind: agent.Deny, NoNote: true}},
	}
	for _, q := range p.Questions {
		question := agent.Question{Key: q.ID, Header: q.Header, Text: q.Text, Other: q.Other, Secret: q.Secret}
		for _, opt := range q.Options {
			question.Options = append(question.Options, agent.QuestionOption{Value: opt.Label, Label: opt.Label, Description: opt.Description})
		}
		a.Questions = append(a.Questions, question)
	}
	return a
}

func (s *session) askUserInput(rpcID, params json.RawMessage) {
	var p userInputRequest
	err := json.Unmarshal(params, &p)
	s.mu.Lock()
	if s.closed || s.closing || s.interrupting || !s.running || (s.turn != "" && p.TurnID != s.turn) {
		s.mu.Unlock()
		return // Codex withdraws requests when the turn is interrupted or ends.
	}
	if err != nil || len(p.Questions) == 0 {
		s.mu.Unlock()
		s.srv.log.Warn("cannot render Codex user input request", "fields", agent.Shape(params))
		s.sendAnswer(rpcID, userInputResponse(nil))
		return
	}
	if s.turn == "" {
		// The question can arrive before the turn/start call returns.
		s.turn = p.TurnID
	}
	// RPC IDs can start over after the app-server restarts. Keep UI drafts
	// scoped to the tool call even when Codex reuses a request ID.
	id := "codex-question-" + p.TurnID + "/" + string(rpcID)
	a := p.approval(id)
	if s.asks == nil {
		s.asks = map[string]ask{}
	}
	s.asks[id] = ask{rpcID: rpcID, method: askUserInput, questions: agent.CloneQuestions(a.Questions)}
	s.events <- a
	s.mu.Unlock()
}

type userInputAnswer struct {
	Answers []string `json:"answers"`
}

func userInputResponse(answers map[string]userInputAnswer) any {
	if answers == nil {
		answers = map[string]userInputAnswer{}
	}
	return map[string]any{"answers": answers}
}

func (k ask) userInputResult(answers map[string][]string) (any, error) {
	result := make(map[string]userInputAnswer, len(k.questions))
	for _, q := range k.questions {
		values := answers[q.Key]
		if len(values) != 1 {
			return nil, agent.ErrQuestionAnswer
		}
		if len(q.Options) != 0 && !q.Other &&
			!slices.ContainsFunc(q.Options, func(o agent.QuestionOption) bool { return o.Value == values[0] }) {
			return nil, agent.ErrQuestionAnswer
		}
		result[q.Key] = userInputAnswer{Answers: values}
	}
	return userInputResponse(result), nil
}

// expireUserInput removes the question without replying to Codex. s.mu is held.
func (s *session) expireUserInput(id string) {
	if k, ok := s.asks[id]; ok && k.method == askUserInput {
		delete(s.asks, id)
		s.events <- agent.ApprovalExpired{ID: id}
	}
}

// resolveUserInput handles Codex withdrawing its request. s.mu is held.
func (s *session) resolveUserInput(params json.RawMessage) {
	var p struct {
		ID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	for id, k := range s.asks {
		if k.method == askUserInput && string(k.rpcID) == string(p.ID) {
			s.expireUserInput(id)
			return
		}
	}
}
