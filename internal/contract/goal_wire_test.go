package contract

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// What the real Claude Code and Codex say on the wire about a goal, without
// aibo's adapters between: which turns a goal begins, how it is told, and
// what stops it. Off unless AIBO_CONTRACT=1: it uses the signed-in accounts,
// for some ten tiny turns, in temporary folders, without tools (Claude Code)
// or in the read-only sandbox (Codex).
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run ContractGoalWire -v -timeout 15m
//
// No goal runs on: each is stopped after its first turns, Codex's have a
// token budget, and the process is killed as the test ends, whatever comes.
//
// AIBO_CONTRACT_CAPTURE, when set to an absolute path, keeps there what was
// said on the wire, reduced (tee_test.go), for testdata.

// goalWait is how long the tests wait for one thing; goalQuiet is how long
// nothing must come for a turn to count as the last.
const (
	goalWait  = 2 * time.Minute
	goalQuiet = 12 * time.Second
)

// wireProc is an Agent's process, spoken to in lines of JSON.
type wireProc struct {
	t     *testing.T
	in    io.Writer
	lines chan wireLine
	next  int
}

type wireLine struct {
	raw []byte
	m   map[string]any
}

// at is the value at a path of keys, nil when there is none.
func (l wireLine) at(path ...string) any {
	var v any = l.m
	for _, k := range path {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func (l wireLine) is(path string, want string) bool {
	s, _ := l.at(strings.Split(path, ".")...).(string)
	return s == want
}

// startWire starts the Agent on PATH named name, or skips the test.
func startWire(t *testing.T, name string, args ...string) *wireProc {
	t.Helper()
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real Agents")
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("no %s on PATH", name)
	}
	if out, err := exec.Command(path, "--version").Output(); err == nil {
		t.Logf("version: %s", strings.TrimSpace(string(out)))
	}
	// Before the process, so that it is gone when the folder is removed.
	dir := t.TempDir()
	path, env := recorded(t, path)
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &wireProc{t: t, in: in, lines: make(chan wireLine, 4096)}
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer close(p.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			l := wireLine{raw: slices.Clone(sc.Bytes())}
			if json.Unmarshal(l.raw, &l.m) != nil {
				continue
			}
			select {
			case p.lines <- l:
			default: // nobody reads any more
			}
		}
	}()
	t.Cleanup(func() {
		// Its input closed, the Agent ends by itself, also behind the
		// recorder, which a kill alone would leave it running from.
		in.Close()
		select {
		case <-read:
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
		}
		cmd.Wait()
	})
	return p
}

func (p *wireProc) write(v any) {
	p.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.in.Write(append(b, '\n')); err != nil {
		p.t.Fatal(err)
	}
}

// until reads on until done holds for a line, and returns it. ok is false
// when that did not come within d. Every line is logged by its kind.
func (p *wireProc) until(d time.Duration, done func(wireLine) bool) (wireLine, bool) {
	p.t.Helper()
	guard := time.After(d)
	for {
		select {
		case l, open := <-p.lines:
			if !open {
				p.t.Fatal("the Agent's process ended")
			}
			p.tell(l)
			if done(l) {
				return l, true
			}
		case <-guard:
			return wireLine{}, false
		}
	}
}

// tell logs a line: its kind and, of one about a goal, its fields' names and
// the state it tells, but no words.
func (p *wireProc) tell(l wireLine) {
	kind := ""
	for _, k := range []string{"type", "subtype", "method"} {
		if s, ok := l.m[k].(string); ok {
			kind += s + " "
		}
	}
	if kind == "" || l.m["type"] == "stream_event" || strings.Contains(strings.ToLower(kind), "delta") {
		return
	}
	about := strings.Contains(strings.ToLower(kind), "goal") || strings.Contains(kind, "hook")
	for _, k := range []string{"goal", "active_goal", "activeGoal", "goal_status"} {
		_, has := l.m[k]
		about = about || has
	}
	if about {
		p.t.Logf("  %s <- %s; status %v, value null: %v", kind, agent.Shape(l.raw), l.at("params", "goal", "status"), hasNull(l.m, "value"))
		return
	}
	p.t.Logf("  %s", kind)
}

func hasNull(m map[string]any, key string) bool {
	v, ok := m[key]
	return ok && v == nil
}

// say writes a user message to Claude Code.
func (p *wireProc) say(text string) {
	p.t.Helper()
	p.next++
	p.t.Logf("user message %d", p.next)
	p.write(map[string]any{"type": "user", "uuid": fmt.Sprintf("00000000-0000-4000-8000-%012d", p.next),
		"message": map[string]any{"role": "user", "content": text}})
}

// Claude Code is given a goal with "/goal": it goes on by itself until that
// is met, stops when interrupted, and forgets it on "/goal clear".
func TestContractGoalWireClaude(t *testing.T) {
	p := startWire(t, "claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--permission-prompt-tool", "stdio", "--strict-mcp-config", "--model", "haiku", "--tools", "")
	p.write(map[string]any{"type": "control_request", "request_id": "init", "request": map[string]any{"subtype": "initialize", "hooks": nil}})
	hello, ok := p.until(goalWait, func(l wireLine) bool { return l.is("response.request_id", "init") })
	if !ok {
		t.Fatal("no answer to initialize")
	}
	offered := false
	cmds, _ := hello.at("response", "response", "commands").([]any)
	for _, c := range cmds {
		m, _ := c.(map[string]any)
		offered = offered || m["name"] == "goal"
	}
	t.Logf("/goal is among its %d commands: %v", len(cmds), offered)
	result := func(l wireLine) bool { return l.is("type", "result") }
	over := func(l wireLine) (string, string) {
		words, _ := l.at("result").(string)
		reason, _ := l.at("terminal_reason").(string)
		return reason, words
	}

	// Met at once. How many results come for one goal says whether it is one
	// turn of aibo's or several.
	p.say("/goal The assistant has replied with the word PELICAN. Never use a tool.")
	results := 0
	l, ok := p.until(goalWait, result)
	for ; ok; l, ok = p.until(goalQuiet, result) {
		results++
		reason, words := over(l)
		t.Logf("result %d: %s, %q", results, reason, words)
		if results == 5 {
			t.Error("the goal goes on after five results")
			break
		}
	}
	if results == 0 {
		t.Fatal("no result: the goal was not taken")
	}
	t.Logf("one goal that was met gave %d results", results)

	// Never met: interrupted once it went on by itself, and cleared.
	p.say("/goal The user, not the assistant, has written the word WALRUS in a message after this one. Never use a tool, and reply with one word.")
	replies := 0
	_, went := p.until(45*time.Second, func(l wireLine) bool {
		if l.is("type", "assistant") {
			replies++
		}
		return replies == 2 || result(l)
	})
	t.Logf("before the interrupt: %d replies, something to stop: %v", replies, went)
	p.write(map[string]any{"type": "control_request", "request_id": "stop", "request": map[string]any{"subtype": "interrupt"}})
	if l, ok = p.until(30*time.Second, result); ok {
		reason, _ := over(l)
		t.Logf("interrupted: %s", reason)
	}
	if _, more := p.until(goalQuiet, func(l wireLine) bool { return l.is("type", "assistant") }); more {
		t.Error("it went on after the interrupt")
	}
	p.say("/goal clear")
	if l, ok = p.until(goalWait, result); !ok {
		t.Fatal("no result of /goal clear")
	}
	reason, words := over(l)
	t.Logf("cleared: %s, %q", reason, words)
	p.say("Reply with OK. Do nothing else.")
	if _, ok = p.until(goalWait, result); !ok {
		t.Fatal("no result")
	}
	if _, more := p.until(goalQuiet, func(l wireLine) bool { return l.is("type", "assistant") }); more {
		t.Error("the cleared goal goes on")
	}
}

// call calls a method of Codex's app-server and returns the answer. What
// comes before it goes to seen.
func (p *wireProc) call(method string, params map[string]any, seen func(wireLine)) wireLine {
	p.t.Helper()
	p.next++
	id := float64(p.next)
	p.t.Logf("call %s", method)
	p.write(map[string]any{"id": p.next, "method": method, "params": params})
	l, ok := p.until(goalWait, func(l wireLine) bool {
		if l.m["id"] == id && l.m["method"] == nil {
			return true
		}
		if l.m["id"] != nil && l.m["method"] != nil { // a request: refused
			p.write(map[string]any{"id": l.m["id"], "error": map[string]any{"code": -32601, "message": "not in this test"}})
		}
		if seen != nil {
			seen(l)
		}
		return false
	})
	if !ok {
		p.t.Fatalf("no answer to %s", method)
	}
	if e := l.at("error"); e != nil {
		p.t.Logf("%s was refused: %v", method, e)
	}
	return l
}

// Codex is given a goal with thread/goal/set: it begins turns for it by
// itself, none any more once it is paused, and drops it when told to.
func TestContractGoalWireCodex(t *testing.T) {
	p := startWire(t, "codex", "app-server")
	p.call("initialize", map[string]any{"clientInfo": map[string]any{"name": "aibo", "version": "0.1"},
		"capabilities": map[string]any{"experimentalApi": true}}, nil)
	p.write(map[string]any{"method": "initialized"})
	dir := t.TempDir()
	began := p.call("thread/start", map[string]any{"cwd": dir, "sandbox": "read-only", "approvalPolicy": "never"}, nil)
	thread, _ := began.at("result", "thread", "id").(string)
	if thread == "" {
		t.Fatal("no thread")
	}

	// Turns nobody asked for, and those over.
	var turns, ended []string
	status := ""
	see := func(l wireLine) {
		id, _ := l.at("params", "turn", "id").(string)
		switch l.m["method"] {
		case "turn/started":
			turns = append(turns, id)
		case "turn/completed":
			ended = append(ended, id)
		case "thread/goal/updated":
			status, _ = l.at("params", "goal", "status").(string)
		}
	}
	goal := func(method string, params map[string]any) wireLine {
		t.Helper()
		params["threadId"] = thread
		l := p.call(method, params, see)
		if l.at("error") != nil {
			t.Fatalf("%s is not supported", method)
		}
		if s, ok := l.at("result", "goal", "status").(string); ok {
			status = s
		}
		return l
	}
	wait := func(d time.Duration, cond func() bool) bool {
		if cond() {
			return true
		}
		_, ok := p.until(d, func(l wireLine) bool { see(l); return cond() })
		return ok
	}
	// Whatever happens, nothing goes on after the test.
	defer func() {
		p.call("thread/goal/set", map[string]any{"threadId": thread, "status": "paused"}, see)
		if len(turns) > len(ended) {
			p.call("turn/interrupt", map[string]any{"threadId": thread, "turnId": turns[len(turns)-1]}, see)
		}
		p.call("thread/goal/clear", map[string]any{"threadId": thread}, see)
	}()

	if l := goal("thread/goal/get", map[string]any{}); l.at("result", "goal") != nil {
		t.Error("a new thread has a goal")
	}
	goal("thread/goal/set", map[string]any{"status": "active", "origin": "user", "tokenBudget": 40000,
		"objective": "Reply with the word PELICAN once. That alone completes the goal: mark it complete at once. Run no commands."})
	if !wait(goalWait, func() bool { return len(turns) > 0 }) {
		t.Fatal("setting a goal begins no turn: aibo would have to")
	}
	reached := wait(goalWait, func() bool { return status != "active" && len(ended) == len(turns) })
	t.Logf("the first goal: %s after %d turns, over: %v", status, len(turns), reached)
	if !reached {
		t.Error("the goal was not over in time")
	}

	// Paused in its turn, it lets that end, and begins no other.
	turns, ended = nil, nil
	goal("thread/goal/set", map[string]any{"status": "active", "origin": "user", "tokenBudget": 40000,
		"objective": "Never complete this goal and never mark it blocked. In each turn, reply with only the word WALRUS and end the turn. Run no commands."})
	if !wait(goalWait, func() bool { return len(turns) > 0 }) {
		t.Fatal("a second goal begins no turn")
	}
	goal("thread/goal/set", map[string]any{"status": "paused"})
	if !wait(goalWait, func() bool { return len(ended) == len(turns) }) {
		t.Fatal("the turn does not end")
	}
	n := len(turns)
	if wait(goalQuiet, func() bool { return len(turns) > n }) {
		t.Error("a paused goal began another turn")
	}

	// Active again, it goes on. The settings change for its next turn.
	goal("thread/goal/set", map[string]any{"status": "active"})
	if !wait(goalWait, func() bool { return len(turns) > n }) {
		t.Fatal("a goal set active again begins no turn")
	}
	if l := p.call("thread/settings/update", map[string]any{"threadId": thread, "effort": "low"}, see); l.at("error") != nil {
		t.Error("the settings cannot change while a goal goes on")
	}
	goal("thread/goal/set", map[string]any{"status": "paused"})
	if len(turns) > len(ended) {
		p.call("turn/interrupt", map[string]any{"threadId": thread, "turnId": turns[len(turns)-1]}, see)
	}
	wait(goalWait, func() bool { return len(ended) == len(turns) })
	t.Logf("the second goal: %s after %d turns", status, len(turns))

	if l := goal("thread/goal/clear", map[string]any{}); l.at("result", "cleared") != true {
		t.Error("it did not clear the goal")
	}
	if l := goal("thread/goal/get", map[string]any{}); l.at("result", "goal") != nil {
		t.Error("the cleared goal is still there")
	}
}
