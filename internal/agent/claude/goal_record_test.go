package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// The attachments are as Claude Code 2.1.358 wrote them to the records of the
// contract tests' sessions, but for the one of a check not passed, which none
// of them held: TestContractGoalRecordClaude looks for it.
const (
	recordSet     = `{"type":"goal_status","met":false,"sentinel":true,"condition":"x"}`
	recordMet     = `{"type":"goal_status","met":true,"condition":"x","reason":"it is there","iterations":2,"durationMs":3430,"tokens":236}`
	recordUnmet   = `{"type":"goal_status","met":false,"condition":"x","reason":"not yet","iterations":1}`
	recordCleared = `{"type":"goal_status","met":true,"sentinel":true,"condition":"x"}`
)

// recording is a session whose record holds the attachments, written at a
// time from now, after a goal turn that ended with result.
func recording(t *testing.T, result string, at time.Duration, attachments ...string) *wire {
	t.Helper()
	w := newWire()
	w.config = filepath.Join(t.TempDir(), "[config]")
	dir := filepath.Join(w.config, "projects", "C--work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.goalTurn(t, "x")
	lines := []string{`{"type":"user","message":{"content":"a \"goal_status\" in words"}}`}
	for _, a := range attachments {
		lines = append(lines, fmt.Sprintf(`{"parentUuid":"p","type":"attachment","timestamp":%q,"attachment":%s}`, time.Now().Add(at).UTC().Format("2006-01-02T15:04:05.000Z"), a))
	}
	lines = append(lines, `{"type":"system","subtype":"stop_hook_summary"}`, `{"type":"attachment","attachment":{"type":"goal_status","met":tr`)
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	g, _ := w.news(`{"type":"system","subtype":"init","session_id":"s1"}`, worked, result)
	wantGoal(t, "before the record", g, agent.Goal{Text: "x"})
	return w
}

// What the output leaves unsaid, the session's record says; what is not
// there, or is of another goal, says nothing.
func TestGoalVerdict(t *testing.T) {
	reached := &agent.Goal{Text: "x", Status: agent.GoalReached, Checks: 2, Reason: "it is there"}
	waiting := &agent.Goal{Text: "x", Status: agent.GoalWaiting}
	for name, c := range map[string]struct {
		result string
		at     time.Duration
		lines  []string
		told   bool
		want   *agent.Goal
	}{
		"met":              {completed, time.Second, []string{recordSet, recordUnmet, recordMet}, true, reached},
		"met, then stops":  {aborted, time.Second, []string{recordSet, recordMet}, true, reached},
		"interrupted":      {aborted, time.Second, []string{recordSet}, true, waiting},
		"not met":          {completed, time.Second, []string{recordSet, recordUnmet}, true, &agent.Goal{Text: "x", Status: agent.GoalWaiting, Checks: 1, Reason: "not yet"}},
		"cleared":          {completed, time.Second, []string{recordSet, recordCleared}, true, nil},
		"the one before":   {aborted, -time.Minute, []string{recordSet, recordMet}, false, nil},
		"another goal":     {completed, time.Second, []string{strings.ReplaceAll(recordMet, `"x"`, `"y"`)}, false, nil},
		"nothing recorded": {completed, time.Second, nil, false, nil},
	} {
		w := recording(t, c.result, c.at, c.lines...)
		evs := w.verdict()
		if len(evs) != map[bool]int{true: 1}[c.told] {
			t.Errorf("%s: %+v", name, evs)
			continue
		}
		if c.told {
			got := evs[0].(agent.GoalChanged).Goal
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Errorf("%s: %+v, want %+v", name, got, c.want)
			}
		}
		if again := w.verdict(); again != nil {
			t.Errorf("%s: told twice: %+v", name, again)
		}
	}
}

// The verdict may be written after the result came, and without a record there
// is nothing to wait for.
func TestGoalVerdictComesLate(t *testing.T) {
	w := recording(t, completed, time.Second, recordSet)
	w.recordWait = time.Minute
	go func() {
		time.Sleep(2 * recordPoll)
		f, err := os.OpenFile(recordPath(w.config, "s1"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "\n{\"type\":\"attachment\",\"timestamp\":%q,\"attachment\":%s}\n", time.Now().UTC().Format(time.RFC3339Nano), recordMet)
	}()
	evs := w.verdict()
	if len(evs) != 1 || evs[0].(agent.GoalChanged).Goal.Status != agent.GoalReached {
		t.Errorf("%+v", evs)
	}

	w = recording(t, completed, time.Second, recordMet)
	w.recordWait, w.config = time.Minute, t.TempDir()
	if evs := w.verdict(); evs != nil {
		t.Errorf("without a record: %+v", evs)
	}
}

func TestConfigDir(t *testing.T) {
	if got := configDir([]string{"CLAUDE_CONFIG_DIR=a", "X=1", "CLAUDE_CONFIG_DIR=b"}); got != "b" {
		t.Errorf("set: %q", got)
	}
	home, err := os.UserHomeDir()
	if got := configDir(nil); err == nil && got != filepath.Join(home, ".claude") {
		t.Errorf("by default: %q", got)
	}
	if got := recordPath(t.TempDir(), "../x"); got != "" {
		t.Errorf("an ID that is a path: %q", got)
	}
}
