package claude

import (
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// How each recorded turn ended (testdata/int.jsonl: one interrupted, then
// one done).
func TestRecordedEndReasons(t *testing.T) {
	_, w, id := run(t, "int", 2)
	turns, err := w.Turns(id)
	if err != nil || len(turns) != 2 {
		t.Fatalf("turns = %+v, %v", turns, err)
	}
	if e := turns[0]; e.Reason != agent.EndCanceled || e.Native != "aborted_streaming" || e.Succeeded() {
		t.Errorf("the interrupted turn = %+v", e)
	}
	if e := turns[1]; e.Reason != agent.EndCompleted || e.Native != "completed" || !e.Succeeded() {
		t.Errorf("the next turn = %+v", e)
	}
}

// Results the recordings lack, written after Claude Code's documented
// fields.
func TestEndReasons(t *testing.T) {
	for _, tc := range []struct {
		result string
		want   agent.TurnEnded
	}{
		{`"subtype":"success"`, agent.TurnEnded{Reason: agent.EndCompleted, Native: "success"}},
		{`"subtype":"success","terminal_reason":"max_turns"`, agent.TurnEnded{Reason: agent.EndLimited, Native: "max_turns"}},
		{`"subtype":"error_max_budget_usd","is_error":true`, agent.TurnEnded{Reason: agent.EndLimited, Native: "error_max_budget_usd"}},
		{`"subtype":"success","terminal_reason":"completed","stop_reason":"max_tokens"`, agent.TurnEnded{Reason: agent.EndLimited, Native: "max_tokens"}},
		{`"subtype":"success","terminal_reason":"completed","stop_reason":"refusal"`, agent.TurnEnded{Reason: agent.EndRefused, Native: "refusal"}},
		{`"subtype":"error_during_execution","is_error":true`, agent.TurnEnded{Reason: agent.EndFailed, Native: "error_during_execution"}},
		{`"subtype":"success","terminal_reason":"brand_new"`, agent.TurnEnded{Native: "brand_new"}},
		{`"is_error":false`, agent.TurnEnded{}},
	} {
		evs := newParser().line([]byte(`{"type":"result",` + tc.result + `}`))
		if len(evs) == 0 || evs[len(evs)-1] != tc.want {
			t.Errorf("%s → %#v, want %#v", tc.result, evs, tc.want)
		}
	}
	// Asked to stop, a turn that got to its end first is still stopped.
	p := newParser()
	p.interrupting = true
	evs := p.line([]byte(`{"type":"result","subtype":"success","terminal_reason":"completed"}`))
	if evs[len(evs)-1] != (agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: "completed"}) {
		t.Errorf("stopped as it ended: %#v", evs)
	}
}
