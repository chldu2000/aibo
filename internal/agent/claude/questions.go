package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

func questions(input json.RawMessage) []agent.Question {
	var in struct {
		Questions []struct {
			Text        string `json:"question"`
			Header      string `json:"header"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	out := make([]agent.Question, 0, len(in.Questions))
	for _, q := range in.Questions {
		question := agent.Question{Key: q.Text, Header: q.Header, Text: q.Text, Multi: q.MultiSelect, Other: true}
		for _, o := range q.Options {
			question.Options = append(question.Options, agent.QuestionOption{Value: o.Label, Label: o.Label, Description: o.Description})
		}
		out = append(out, question)
	}
	return out
}

func (s *session) RespondQuestion(_ context.Context, id string, answers map[string][]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.parser.asks[id]
	if !ok || r.ToolName != "AskUserQuestion" {
		return errors.New("no such question request pending")
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(r.Input, &input); err != nil {
		return err
	}
	if input == nil {
		return errors.New("missing question input")
	}
	joined := make(map[string]string, len(answers))
	for key, values := range answers {
		joined[key] = strings.Join(values, ", ")
	}
	encoded, err := json.Marshal(joined)
	if err != nil {
		return err
	}
	input["answers"] = encoded
	return s.respondToTool(id, map[string]any{"behavior": "allow", "updatedInput": input})
}
