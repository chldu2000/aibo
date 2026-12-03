package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

type questionReplyBuffer struct{ bytes.Buffer }

func (*questionReplyBuffer) Close() error { return nil }

// Request and response pairs captured from Claude Code 2.1.334.
func TestAskUserQuestion(t *testing.T) {
	data, err := os.ReadFile("testdata/questions.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i, tc := range []struct {
		name    string
		answers map[string][]string
	}{
		{"choices", map[string][]string{"Which color do you prefer?": {"Blue"}, "Which pets do you have?": {"Cat", "Fish"}}},
		{"other", map[string][]string{"Which color do you prefer?": {"Green, like moss"}, "Which pets do you have?": {"Cat", "a parrot named Kiwi"}}},
		{"decline", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdin := &questionReplyBuffer{}
			s := &session{parser: newParser(), stdin: stdin}
			a := ask(t, s.parser, lines[2*i])
			if a.Action != agent.ActionQuestion || a.Tool != "AskUserQuestion" || a.ToolID == "" ||
				len(a.Options) != 1 || a.Options[0].Kind != agent.Deny {
				t.Fatalf("request = %+v", a)
			}
			if err := s.RespondApproval(t.Context(), a.ID, optOnce, ""); err == nil {
				t.Fatal("a question can only be answered or declined")
			}
			if tc.answers != nil {
				want := []agent.Question{
					{Key: "Which color do you prefer?", Text: "Which color do you prefer?", Header: "Color", Other: true,
						Options: []agent.QuestionOption{{Value: "Red", Label: "Red", Description: "Choose Red"}, {Value: "Blue", Label: "Blue", Description: "Choose Blue"}}},
					{Key: "Which pets do you have?", Text: "Which pets do you have?", Header: "Pets", Other: true, Multi: true,
						Options: []agent.QuestionOption{{Value: "Cat", Label: "Cat", Description: "Choose Cat"}, {Value: "Dog", Label: "Dog", Description: "Choose Dog"}, {Value: "Fish", Label: "Fish", Description: "Choose Fish"}}},
				}
				if !reflect.DeepEqual(a.Questions, want) {
					t.Fatalf("questions = %+v", a.Questions)
				}
				if err := s.RespondQuestion(t.Context(), a.ID, tc.answers); err != nil {
					t.Fatal(err)
				}
			} else if err := s.RespondApproval(t.Context(), a.ID, a.Options[0].ID, ""); err != nil {
				t.Fatal(err)
			}
			var got, want struct {
				Type     string
				Response struct {
					RequestID string `json:"request_id"`
					Subtype   string
					Response  struct {
						Behavior     string
						Message      string
						Interrupt    bool
						UpdatedInput map[string]any
					}
				}
			}
			if err := json.Unmarshal(stdin.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(lines[2*i+1]), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("reply = %s; captured %s", stdin.String(), lines[2*i+1])
			}
			if err := s.RespondQuestion(t.Context(), a.ID, tc.answers); err == nil {
				t.Error("answered the same request twice")
			}
		})
	}
}
