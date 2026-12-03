package shell_test

import (
	"encoding/json"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestFormQuestionControls(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		edit         func(click func(string), replace func(string), blocked func())
		want         map[string][]string
	}{
		{
			name: "single with custom",
			schema: `"value":{"type":"string","oneOf":[{"const":"red","title":"Red"},{"const":"blue","title":"Blue"}],"default":"red"},
				"value_custom":{"type":"string","title":"Value (other)"}`,
			edit: func(click func(string), replace func(string), blocked func()) {
				click(locales.QuestionChoiceLabel(1, 1, 2, "Blue"))
				click(locales.QuestionOtherLabel(1, 1))
				blocked()
				replace("Green")
			},
			want: map[string][]string{"value_custom": {"Green"}},
		},
		{
			name:   "multi with bounds and default",
			schema: `"value":{"type":"array","items":{"enum":["A","B","C"]},"default":["A"],"minItems":2,"maxItems":2}`,
			edit: func(click func(string), _ func(string), blocked func()) {
				blocked()
				click(locales.QuestionChoiceLabel(1, 1, 2, "B"))
				click(locales.QuestionChoiceLabel(1, 1, 3, "C"))
				blocked()
				click(locales.QuestionChoiceLabel(1, 1, 3, "C"))
			},
			want: map[string][]string{"value": {"A", "B"}},
		},
		{
			name:   "constrained text",
			schema: `"value":{"type":"string","minLength":2,"maxLength":4,"pattern":"^[A-Z]"}`,
			edit: func(_ func(string), replace func(string), blocked func()) {
				blocked()
				for _, invalid := range []string{"A", "lower", "Abcde"} {
					replace(invalid)
					blocked()
				}
				replace("Ab")
			},
			want: map[string][]string{"value": {"Ab"}},
		},
		{
			name:   "text format",
			schema: `"value":{"type":"string","format":"date"}`,
			edit: func(_ func(string), replace func(string), blocked func()) {
				replace("2026-02-30")
				blocked()
				replace("2026-12-04")
			},
			want: map[string][]string{"value": {"2026-12-04"}},
		},
		{
			name:   "decimal number",
			schema: `"value":{"type":"number","minimum":-2,"maximum":2}`,
			edit: func(_ func(string), replace func(string), blocked func()) {
				blocked()
				replace("3.5")
				blocked()
				replace("-1.25")
			},
			want: map[string][]string{"value": {"-1.25"}},
		},
		{
			name:   "integer",
			schema: `"value":{"type":"integer","minimum":0,"maximum":10}`,
			edit: func(_ func(string), replace func(string), blocked func()) {
				replace("2.5")
				blocked()
				replace("2")
			},
			want: map[string][]string{"value": {"2"}},
		},
		{
			name:   "boolean switch",
			schema: `"value":{"type":"boolean"}`,
			edit: func(click func(string), _ func(string), blocked func()) {
				blocked()
				click(locales.QuestionInputLabel(1, 1))
				click(locales.QuestionInputLabel(1, 1))
			},
			want: map[string][]string{"value": {"false"}},
		},
		{
			name:   "false default",
			schema: `"value":{"type":"boolean","default":false}`,
			want:   map[string][]string{"value": {"false"}},
		},
		{
			name:   "decimal default",
			schema: `"value":{"type":"number","default":-1.25}`,
			want:   map[string][]string{"value": {"-1.25"}},
		},
		{
			name:   "text default and unset optional",
			schema: `"value":{"type":"string","default":"Preset"},"optional":{"type":"number"}`,
			want:   map[string][]string{"value": {"Preset"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			questions, err := agent.ElicitationQuestions(json.RawMessage(
				`{"type":"object","properties":{` + tc.schema + `},"required":["value"]}`))
			if err != nil {
				t.Fatal(err)
			}
			tt, decisions, status := questionTester(t, agent.ApprovalRequested{
				ID: "ask", Action: agent.ActionQuestion, Reason: "Set preferences", Questions: questions,
				Options: []agent.ApprovalOption{{ID: "decline", Kind: agent.Deny, NoNote: true}},
			})
			if !tt.HasText("Set preferences") || !tt.HasText(locales.QuestionRequired("value")) {
				t.Fatalf("missing form message or field label: %q", tt.Texts())
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("%v; the window shows %q", err, tt.Texts())
				}
			}
			replace := func(text string) {
				click(locales.QuestionInputLabel(1, 1))
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type(text)
			}
			blocked := func() {
				t.Helper()
				_ = tt.Click(locales.QuestionSubmitLabel(1))
				if status().Approvals != 1 {
					t.Fatalf("invalid form submitted: %q", tt.Texts())
				}
			}
			if tc.edit != nil {
				tc.edit(click, replace, blocked)
			}
			click(locales.QuestionSubmitLabel(1))
			checkQuestionDecision(t, decisions, tc.want)
		})
	}
}
