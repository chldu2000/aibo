package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// ElicitationResult is shared by ACP and Codex MCP elicitations. A non-nil
// content pointer preserves an empty object on accept.
type ElicitationResult struct {
	Action  string          `json:"action"`
	Content *map[string]any `json:"content,omitempty"`
}

type schemaChoices struct {
	Enum      []string `json:"enum"`
	EnumNames []string `json:"enumNames"`
	OneOf     []struct {
		Const       *string `json:"const"`
		Title       string  `json:"title"`
		Description string  `json:"description"`
	} `json:"oneOf"`
}

func (s schemaChoices) options() ([]QuestionOption, bool) {
	if s.Enum == nil && s.OneOf == nil {
		return nil, true
	}
	if (s.Enum != nil && s.OneOf != nil) || (s.EnumNames != nil && len(s.EnumNames) != len(s.Enum)) {
		return nil, false
	}
	var options []QuestionOption
	for i, v := range s.Enum {
		label := v
		if s.EnumNames != nil {
			label = s.EnumNames[i]
		}
		options = append(options, QuestionOption{Value: v, Label: label})
	}
	for _, v := range s.OneOf {
		if v.Const == nil {
			return nil, false
		}
		label := v.Title
		if label == "" {
			label = *v.Const
		}
		options = append(options, QuestionOption{Value: *v.Const, Label: label, Description: v.Description})
	}
	seen := make(map[string]bool, len(options))
	for _, option := range options {
		if seen[option.Value] {
			return nil, false
		}
		seen[option.Value] = true
	}
	return options, len(options) > 0
}

// ElicitationQuestions parses the flat form schema used by ACP and MCP.
// JSON member order is kept so adjacent OpenCode Other properties can
// share a question with the choice they follow.
func ElicitationQuestions(raw json.RawMessage) ([]Question, error) {
	var schema struct {
		Type       string
		Properties json.RawMessage
		Required   []string
	}
	if json.Unmarshal(raw, &schema) != nil || schema.Type != "object" {
		return nil, errors.New("expected a form object schema")
	}
	d := json.NewDecoder(bytes.NewReader(schema.Properties))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, errors.New("expected an object of form properties")
	}
	required := make(map[string]bool, len(schema.Required))
	for _, key := range schema.Required {
		required[key] = true
	}
	seen := make(map[string]bool)
	var questions []Question
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return nil, errors.New("invalid or duplicate form property")
		}
		seen[key] = true
		var prop json.RawMessage
		if err := d.Decode(&prop); err != nil {
			return nil, errors.New("invalid form property")
		}
		q, ok := parseQuestion(key, prop, required[key])
		if !ok {
			return nil, fmt.Errorf("unrenderable form property (%s)", Shape(prop))
		}
		if n := len(questions); n > 0 {
			prev := &questions[n-1]
			if prev.Custom == nil && len(prev.Options) > 0 && q.Field.Type == QuestionString &&
				len(q.Options) == 0 && key == prev.Key+"_custom" {
				prev.Other, prev.Custom = true, &q
				continue
			}
		}
		questions = append(questions, q)
	}
	for key := range required {
		if !seen[key] {
			return nil, errors.New("required property missing from form schema")
		}
	}
	return questions, nil
}

func parseQuestion(key string, raw json.RawMessage, required bool) (Question, bool) {
	var p struct {
		QuestionField
		schemaChoices
		Title, Description string
		Default            json.RawMessage
		Items              *struct {
			Type string
			schemaChoices
			AnyOf json.RawMessage
		}
	}
	if json.Unmarshal(raw, &p) != nil {
		return Question{}, false
	}
	f := p.QuestionField
	f.Required = required
	header := p.Title
	if header == "" {
		header = key
	}
	q := Question{Key: key, Header: header, Text: p.Description, Field: &f}
	var ok bool
	switch f.Type {
	case QuestionString:
		q.Options, ok = p.options()
		_, patternErr := regexp.Compile(f.Pattern)
		ok = ok && patternErr == nil && validStringFormat(f.Format) &&
			f.MinLength >= 0 && (f.MaxLength == nil || *f.MaxLength >= f.MinLength)
	case QuestionArray:
		if p.Items == nil || (p.Items.Type != "" && p.Items.Type != "string") {
			return Question{}, false
		}
		choices := p.Items.schemaChoices
		if len(p.Items.AnyOf) > 0 {
			if choices.Enum != nil || choices.OneOf != nil || json.Unmarshal(p.Items.AnyOf, &choices.OneOf) != nil {
				return Question{}, false
			}
		}
		q.Multi = true
		q.Options, ok = choices.options()
		ok = ok && len(q.Options) > 0 && f.MinItems >= 0 &&
			(f.MaxItems == nil || *f.MaxItems >= f.MinItems)
	case QuestionNumber, QuestionInteger, QuestionBoolean:
		ok = true
	}
	if !ok {
		return Question{}, false
	}
	if len(p.Default) == 0 || bytes.Equal(p.Default, []byte("null")) {
		return q, true
	}
	f.Default, ok = questionDefault(f.Type, p.Default)
	// A default can be edited to satisfy constraints. It has to use
	// the right type and, for choice fields, refer to a visible option.
	unconstrained := q
	unconstrained.Field = &QuestionField{Type: f.Type}
	return q, ok && unconstrained.addAnswer(map[string][]string{key: f.Default}, make(map[string]any))
}

func questionDefault(kind QuestionType, raw json.RawMessage) ([]string, bool) {
	switch kind {
	case QuestionArray:
		var values []string
		err := json.Unmarshal(raw, &values)
		return values, err == nil && values != nil
	case QuestionString:
		var value string
		err := json.Unmarshal(raw, &value)
		return []string{value}, err == nil
	default:
		return []string{string(raw)}, true
	}
}

func validStringFormat(format string) bool {
	switch format {
	case "", "email", "uri", "date", "date-time":
		return true
	}
	return false
}
