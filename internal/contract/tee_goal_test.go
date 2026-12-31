package contract

import (
	"bytes"
	"regexp"
	"testing"
)

// goalKeys hold a goal, or null for none.
var goalKeys = set("goal", "active_goal", "value")

// publicModel matches the makers' names of their models. Any other, as one
// the user configured, is left out.
var publicModel = regexp.MustCompile(`^(claude|gpt|codex|o\d)[A-Za-z0-9.\-]*(\[1m\])?$|^(default|haiku|sonnet|opus|<synthetic>)$`)

func modelName(s string) string {
	if publicModel.MatchString(s) {
		return s
	}
	return "<model>"
}

// Of a goal the copy keeps the state and the counts, of the settings the
// model and the effort: neither what the goal is nor why it is not reached.
func TestRecordingTellsOfGoalsAndModels(t *testing.T) {
	var out bytes.Buffer
	r := &recorder{to: &out, key: []byte("k")}
	for _, line := range []string{
		`{"id":4,"method":"thread/goal/set","params":{"threadId":"secret-t","objective":"secret PELICAN","status":"active","tokenBudget":9}}`,
		`{"method":"thread/goal/updated","params":{"threadId":"secret-t","goal":{"threadId":"secret-t","objective":"secret","status":"complete","tokensUsed":7,"timeUsedSeconds":2,"createdAt":5}}}`,
		`{"id":5,"result":{"goal":null}}`,
		`{"id":6,"result":{"cleared":true}}`,
		`{"type":"active_goal","value":{"condition":"secret WALRUS","iterations":2,"last_reason":"secret"}}`,
		`{"type":"active_goal","value":null}`,
		`{"type":"assistant","message":{"model":"claude-haiku-4-5","content":[]}}`,
		`{"type":"control_request","request":{"subtype":"set_model","model":"secret-model"}}`,
		`{"method":"thread/settings/updated","params":{"threadSettings":{"model":"gpt-5.6-luna","effort":"low","cwd":"/secret"}}}`,
	} {
		r.record("got", []byte(line))
	}
	id := r.name("secret-t")
	want := `{"got":{"id":4,"method":"thread/goal/set","params":{"objective":"\u003ctext PELICAN\u003e","status":"active","threadId":"` + id + `","tokenBudget":9}}}
{"got":{"method":"thread/goal/updated","params":{"goal":{"objective":"\u003ctext\u003e","status":"complete","threadId":"` + id + `","timeUsedSeconds":2,"tokensUsed":7},"threadId":"` + id + `"}}}
{"got":{"id":5,"result":{"goal":null}}}
{"got":{"id":6,"result":{"cleared":true}}}
{"got":{"type":"active_goal","value":{"condition":"\u003ctext WALRUS\u003e","iterations":2,"last_reason":"\u003ctext\u003e"}}}
{"got":{"type":"active_goal","value":null}}
{"got":{"message":{"model":"claude-haiku-4-5"},"type":"assistant"}}
{"got":{"request":{"model":"\u003cmodel\u003e","subtype":"set_model"},"type":"control_request"}}
{"got":{"method":"thread/settings/updated","params":{"threadSettings":{"effort":"low","model":"gpt-5.6-luna"}}}}
`
	if out.String() != want {
		t.Errorf("recorded:\n%s\nwant:\n%s", out.String(), want)
	}
}
