package agent

import (
	"encoding/json"
	"errors"
	"math/big"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type QuestionType string

const (
	QuestionString  QuestionType = "string"
	QuestionArray   QuestionType = "array"
	QuestionNumber  QuestionType = "number"
	QuestionInteger QuestionType = "integer"
	QuestionBoolean QuestionType = "boolean"
)

// QuestionField holds the constraints and initial value of a form input.
// Default uses the QuestionAnswerer representation. Nil means no default.
type QuestionField struct {
	Type             QuestionType
	Required         bool
	Default          []string
	Format, Pattern  string
	MinLength        int
	MaxLength        *int
	MinItems         int
	MaxItems         *int
	Minimum, Maximum json.Number
}

func (q Question) clone() Question {
	q.Options = slices.Clone(q.Options)
	if q.Field != nil {
		field := *q.Field
		field.Default = slices.Clone(field.Default)
		if field.MaxLength != nil {
			maximum := *field.MaxLength
			field.MaxLength = &maximum
		}
		if field.MaxItems != nil {
			maximum := *field.MaxItems
			field.MaxItems = &maximum
		}
		q.Field = &field
	}
	if q.Custom != nil {
		custom := q.Custom.clone()
		q.Custom = &custom
	}
	return q
}

// CloneQuestions copies the prompts and their mutable data.
func CloneQuestions(questions []Question) []Question {
	clone := slices.Clone(questions)
	for i, q := range clone {
		clone[i] = q.clone()
	}
	return clone
}

// ErrQuestionAnswer indicates a missing or invalid answer.
var ErrQuestionAnswer = errors.New("a question answer is missing or invalid")

// QuestionContent validates and converts form answers for elicitation results.
// Only properties declared by the form are included.
func QuestionContent(questions []Question, answers map[string][]string) (map[string]any, error) {
	content := make(map[string]any)
	for _, q := range questions {
		if !q.addAnswer(answers, content) {
			return nil, ErrQuestionAnswer
		}
	}
	return content, nil
}

func (q Question) addAnswer(answers map[string][]string, content map[string]any) bool {
	if q.Custom != nil && !q.Custom.addAnswer(answers, content) {
		return false
	}
	values, present := answers[q.Key]
	f := q.Field
	if f == nil {
		return len(values) > 0
	}
	if !present {
		// OpenCode's Other input can supply the answer in a separate property.
		return !f.Required || (q.Custom != nil && content[q.Custom.Key] != nil)
	}
	if f.Required && f.Type == QuestionString && len(q.Options) == 0 &&
		len(values) == 1 && strings.TrimSpace(values[0]) == "" {
		return false
	}
	if len(q.Options) > 0 {
		seen := make(map[string]bool, len(values))
		for _, value := range values {
			if seen[value] || !slices.ContainsFunc(q.Options, func(o QuestionOption) bool { return o.Value == value }) {
				return false
			}
			seen[value] = true
		}
	}
	if q.Custom != nil && !q.Multi && content[q.Custom.Key] != nil {
		return false
	}
	value, ok := f.value(values)
	if ok {
		content[q.Key] = value
	}
	return ok
}

func (f QuestionField) value(values []string) (any, bool) {
	if f.Type == QuestionArray {
		return append([]string{}, values...), withinCount(len(values), f.MinItems, f.MaxItems)
	}
	if len(values) != 1 {
		return nil, false
	}
	value := values[0]
	switch f.Type {
	case QuestionString:
		return value, withinCount(utf8.RuneCountInString(value), f.MinLength, f.MaxLength) &&
			matchesPattern(f.Pattern, value) && matchesFormat(f.Format, value)
	case QuestionBoolean:
		return value == "true", value == "true" || value == "false"
	case QuestionNumber, QuestionInteger:
		if !json.Valid([]byte(value)) || strings.TrimSpace(value) != value {
			return nil, false
		}
		n, ok := new(big.Rat).SetString(value)
		if !ok || (f.Type == QuestionInteger && !n.IsInt()) {
			return nil, false
		}
		if minimum, ok := new(big.Rat).SetString(string(f.Minimum)); ok && n.Cmp(minimum) < 0 {
			return nil, false
		}
		if maximum, ok := new(big.Rat).SetString(string(f.Maximum)); ok && n.Cmp(maximum) > 0 {
			return nil, false
		}
		if f.Type == QuestionInteger {
			return json.Number(n.Num().String()), true
		}
		return json.Number(value), true
	}
	return nil, false
}

func withinCount(count, min int, max *int) bool {
	return count >= min && (max == nil || count <= *max)
}

func matchesPattern(pattern, value string) bool {
	if pattern == "" {
		return true
	}
	ok, _ := regexp.MatchString(pattern, value)
	return ok
}

func matchesFormat(format, value string) bool {
	switch format {
	case "":
		return true
	case "email":
		address, err := mail.ParseAddress(value)
		return err == nil && address.Address == value
	case "uri":
		u, err := url.Parse(value)
		return err == nil && u.IsAbs() && !strings.ContainsAny(value, " \t\r\n")
	case "date":
		_, err := time.Parse(time.DateOnly, value)
		return err == nil
	case "date-time":
		_, err := time.Parse(time.RFC3339, strings.ToUpper(value))
		return err == nil
	}
	return false
}
