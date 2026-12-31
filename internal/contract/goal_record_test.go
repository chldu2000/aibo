package contract

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// goalRecords are the goal_status lines of a Claude Code session's record on
// disk, nil while there is none. Nothing else of it is looked at.
func goalRecords(t *testing.T, session string) []wireLine {
	t.Helper()
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		config = filepath.Join(home, ".claude")
	}
	projects := filepath.Join(config, "projects")
	es, _ := os.ReadDir(projects)
	var out []wireLine
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(projects, e.Name(), session+".jsonl"))
		if err != nil {
			continue
		}
		for _, line := range bytes.Split(b, []byte("\n")) {
			l := wireLine{raw: line}
			if bytes.Contains(line, []byte(`"goal_status"`)) && json.Unmarshal(line, &l.m) == nil && l.is("attachment.type", "goal_status") {
				out = append(out, l)
			}
		}
	}
	return out
}

// Where Claude Code says how a goal stands: on its output, with the events of
// hooks where it has the option for them; in the words of "/goal" alone; and
// in the session's record, which aibo's adapter goes by. It shows the fields
// of what is about the goal, and the words only of "/goal", all about the
// goals given here.
//
// Two goals, without tools, in a temporary folder. The first is interrupted
// after six replies, if it is not met by then, and the second after two.
// Captured, the record's lines are in a file of their own, after the output's.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run ContractGoalRecordClaude -v -timeout 10m
func TestContractGoalRecordClaude(t *testing.T) {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--permission-prompt-tool", "stdio", "--strict-mcp-config", "--model", "haiku", "--tools", ""}
	if os.Getenv("AIBO_CONTRACT") == "1" {
		const hooks = "--include-hook-events"
		if path, err := exec.LookPath("claude"); err == nil {
			if help, _ := exec.Command(path, "--help").Output(); strings.Contains(string(help), hooks) {
				args = append(args, hooks)
			}
		}
		t.Logf("events of hooks: %v", args[len(args)-1] == hooks)
	}
	p := startWire(t, "claude", args...)
	p.write(map[string]any{"type": "control_request", "request_id": "init", "request": map[string]any{"subtype": "initialize", "hooks": nil}})
	if _, ok := p.until(goalWait, func(l wireLine) bool { return l.is("response.request_id", "init") }); !ok {
		t.Fatal("no answer to initialize")
	}

	session := ""
	// turn sends text, interrupts after so many replies, and returns the
	// result.
	turn := func(text string, replies int) wireLine {
		t.Helper()
		p.say(text)
		n, stopped := 0, false
		l, ok := p.until(goalWait, func(l wireLine) bool {
			if l.is("subtype", "init") {
				session, _ = l.m["session_id"].(string)
			}
			if l.is("type", "assistant") && !l.is("message.model", "<synthetic>") {
				n++
			}
			if n >= replies && !stopped {
				stopped = true
				p.write(map[string]any{"type": "control_request", "request_id": "stop", "request": map[string]any{"subtype": "interrupt"}})
			}
			return l.is("type", "result")
		})
		if !ok {
			t.Fatal("no result")
		}
		t.Logf("  result after %d replies: %v, %v, interrupted %v", n, l.m["subtype"], l.m["terminal_reason"], stopped)
		return l
	}
	status := func(when string) {
		t.Helper()
		words, _ := turn("/goal", 2).at("result").(string)
		t.Logf("\"/goal\" alone, %s: %.400q", when, words)
	}
	var kept bytes.Buffer
	rec := &recorder{to: &kept, key: []byte(captureKey())}
	seen := 0
	// recorded waits for the record to say more, up to what done wants, and
	// shows it.
	recorded := func(when string, met, sentinel bool) {
		t.Helper()
		var ls []wireLine
		want := func() bool {
			if len(ls) <= seen {
				return false
			}
			last := ls[len(ls)-1]
			return (last.at("attachment", "met") == true) == met && (last.at("attachment", "sentinel") == true) == sentinel
		}
		began := time.Now()
		for ls = goalRecords(t, session); !want() && time.Since(began) < 5*time.Second; ls = goalRecords(t, session) {
			time.Sleep(50 * time.Millisecond)
		}
		for _, l := range ls[min(seen, len(ls)):] {
			raw, _ := json.Marshal(l.at("attachment"))
			t.Logf("  record: %s; met %v, sentinel %v, iterations %v", agent.Shape(raw), l.at("attachment", "met"), l.at("attachment", "sentinel"), l.at("attachment", "iterations"))
			rec.record("record", l.raw)
		}
		if !want() {
			t.Errorf("%s, the record does not end with met %v, sentinel %v", when, met, sentinel)
		}
		t.Logf("%s: told after %v", when, time.Since(began).Round(time.Millisecond))
		seen = len(ls)
	}

	// Two replies are needed, so that a check that does not pass shows too.
	l := turn("/goal The assistant has sent two separate messages, each with only the word HERON: one is not enough. Never use a tool, and send only one word at a time.", 6)
	if l.is("terminal_reason", "completed") {
		recorded("met", true, false)
	} else {
		t.Error("the first goal was not met in six replies")
		recorded("not met", false, false)
	}
	status("after the first goal")

	turn("/goal The user, not the assistant, has written the word WALRUS in a message after this one. Never use a tool, and reply with one word.", 2)
	ls := goalRecords(t, session)
	if len(ls) > seen && ls[len(ls)-1].at("attachment", "met") == true {
		t.Error("a goal interrupted is recorded as met")
	}
	status("while the second goal waits")
	turn("/goal clear", 2)
	recorded("cleared", true, true)
	status("without a goal")

	if dir := os.Getenv("AIBO_CONTRACT_CAPTURE"); dir != "" {
		f, err := launchFile(filepath.Join(dir, t.Name()))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.Write(kept.Bytes()); err != nil {
			t.Fatal(err)
		}
		t.Logf("the record's lines are in %s", f.Name())
	}
}

// Of the record, the copy keeps how the goal stands, not its words.
func TestRecordingTellsOfGoalRecords(t *testing.T) {
	var out bytes.Buffer
	r := &recorder{to: &out, key: []byte("k")}
	r.record("record", []byte(`{"type":"attachment","cwd":"secret","attachment":{"type":"goal_status","met":true,"condition":"secret HERON","reason":"secret","iterations":2,"durationMs":3,"tokens":4}}`))
	want := `{"record":{"attachment":{"condition":"\u003ctext HERON\u003e","durationMs":3,"iterations":2,"met":true,"reason":"\u003ctext\u003e","tokens":4,"type":"goal_status"},"type":"attachment"}}` + "\n"
	if out.String() != want {
		t.Errorf("recorded:\n%s\nwant:\n%s", out.String(), want)
	}
}
