package contract

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// Recording what aibo and an Agent say to each other: with
// AIBO_CONTRACT_CAPTURE=<dir>, the tests start the Agent through this test
// binary, which passes everything on and keeps a reduced copy (reduce). Each
// launch has a file of its own, that begins with the reduced command line.

// The environment that makes this binary the proxy of the Agent at teeOf,
// recording to a new file named after teeTo, its IDs replaced with teeKey.
const (
	teeOf  = "AIBO_CONTRACT_TEE_OF"
	teeTo  = "AIBO_CONTRACT_TEE_TO"
	teeKey = "AIBO_CONTRACT_TEE_KEY"
)

// captureKey is this run's alone and never written down: the launches of a
// run name an ID alike, and nobody can check a guess at one.
var captureKey = sync.OnceValue(rand.Text)

func TestMain(m *testing.M) {
	if path := os.Getenv(teeOf); path != "" {
		os.Exit(tee(path, os.Getenv(teeTo)))
	}
	os.Exit(m.Run())
}

// tee runs the Agent at path with this process's arguments, input and
// output, and returns its exit code.
func tee(path, to string) int {
	key := os.Getenv(teeKey)
	if key == "" {
		fmt.Fprintln(os.Stderr, teeKey+" is not set")
		return 1
	}
	f, err := launchFile(to)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer f.Close()
	os.Unsetenv(teeOf)
	os.Unsetenv(teeTo)
	os.Unsetenv(teeKey)
	rec := &recorder{to: f, key: []byte(key)}
	rec.launch(path, os.Args[1:])
	cmd := exec.Command(path, os.Args[1:]...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return 1
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	go func() {
		rec.pass("sent", os.Stdin, in)
		in.Close()
	}()
	rec.pass("got", out, os.Stdout)
	if err := cmd.Wait(); err != nil {
		return max(cmd.ProcessState.ExitCode(), 1)
	}
	return 0
}

// launchFile makes the next free file of those named after to, in the order
// of the launches: to-01.jsonl, to-02.jsonl. Launches at once get one each.
func launchFile(to string) (*os.File, error) {
	for i := 1; ; i++ {
		f, err := os.OpenFile(fmt.Sprintf("%s-%02d.jsonl", to, i), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
}

// recorder writes the reduced lines of both directions, in the order they
// passed, with the IDs in them replaced.
type recorder struct {
	mu  sync.Mutex
	to  io.Writer
	key []byte
}

// What the copy keeps of a command line: these words, and the IDs after the
// flags that take one. Any other argument is only counted.
var (
	keptArgs = set("app-server", "-p", "--input-format", "--output-format", "--verbose",
		"--include-partial-messages", "--forward-subagent-text", "--replay-user-messages",
		"--permission-prompt-tool", "--model", "--effort", "--resume", "--resume-session-at", "--fork-session",
		"--permission-mode", "--allow-dangerously-skip-permissions", "--tools", "--disable-slash-commands",
		"--settings", "--add-dir", "--mcp-config", "--strict-mcp-config", "--allowedTools", "--disallowedTools")
	idArgs = set("--resume", "--resume-session-at")
)

// launch records which Agent is started, and with what.
func (r *recorder) launch(path string, args []string) {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if name != "claude" && name != "codex" {
		name = "other"
	}
	out := []string{}
	for i, a := range args {
		switch {
		case i > 0 && idArgs[args[i-1]]:
			out = append(out, r.name(a))
		case keptArgs[a]:
			out = append(out, a)
		default:
			out = append(out, "<arg>")
		}
	}
	r.write("launch", map[string]any{"agent": name, "args": out})
}

func (r *recorder) write(what string, v any) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.Encode(map[string]any{what: v})
	r.to.Write(b.Bytes())
}

// pass copies lines from from to to, recording each before it goes on.
func (r *recorder) pass(dir string, from io.Reader, to io.Writer) {
	br := bufio.NewReader(from)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			r.record(dir, line)
			if _, err := to.Write(line); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (r *recorder) record(dir string, line []byte) {
	var v map[string]any
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return
	}
	method, _ := v["method"].(string)
	if v["type"] == "stream_event" || strings.Contains(strings.ToLower(method), "delta") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out, ok := r.reduce(v).(map[string]any)
	if !ok {
		return
	}
	r.write(dir, out)
}

// What the copy keeps: containers are looked into, IDs replaced, plain
// values kept, and of text only that it was there, and the words of the
// tests in it. Everything else, as paths, settings, accounts and commands,
// is left out.
var (
	keptContainers = set("message", "content", "request", "response", "params", "result", "item", "turn", "turns", "thread", "sandbox", "error", "input", "goal", "active_goal", "goal_status", "value", "applied", "settings", "threadSettings", "attachment")
	keptIDs        = set("id", "uuid", "session_id", "request_id", "message_uuid", "threadId", "forkedFromId", "turnId", "lastTurnId", "expectedTurnId", "clientUserMessageId", "clientId", "tool_use_id", "user_message_id", "beforeTurnId")
	keptValues     = set("type", "subtype", "role", "method", "status", "priority", "isReplay", "is_error", "terminal_reason", "stop_reason", "cancelled", "code", "still_queued",
		"dry_run", "canRewind", "insertions", "deletions", "skippedLinks", "historyMode",
		"cleared", "met", "sentinel", "durationMs", "tokens", "hook_event", "outcome", "iterations", "timeUsedSeconds", "tokensUsed", "tokenBudget", "origin", "effort", "effortLevel")
	// keptCounts are lists, as of paths, of which only the length is kept.
	keptCounts = set("filesChanged")
	keptText   = set("text", "content", "objective", "condition", "last_reason", "reason")
	testWords  = []string{"ALPHA", "PELICAN", "WALRUS", "OTTER", "HERON", "NONE", "CANNOT"}
)

func set(keys ...string) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		out[k] = true
	}
	return out
}

func (r *recorder) reduce(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			s, isText := x.(string)
			_, isNumber := x.(json.Number)
			_, isBool := x.(bool)
			_, isObject := x.(map[string]any)
			list, isList := x.([]any)
			switch {
			case isList && keptCounts[k]:
				out[k] = len(list)
			case k == "input" && isObject:
				// A tool's parameters, whose names mean anything. What a
				// user says to Codex is a list.
			case isText && keptIDs[k]:
				out[k] = r.name(s)
			case isText && k == "model":
				out[k] = modelName(s)
			case x == nil && goalKeys[k]:
				out[k] = nil
			case isText && keptText[k]:
				out[k] = words(s)
			case (isText || isNumber || isBool) && (keptValues[k] || isNumber && k == "id"):
				out[k] = x
			case keptContainers[k] && !isText && x != nil:
				if y := r.reduce(x); y != nil {
					out[k] = y
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	case []any:
		var out []any
		for _, x := range v {
			if y := r.reduce(x); y != nil {
				out = append(out, y)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// name replaces an ID, the same way for the same key, so that lines about the
// same thing still say so, also in the files of other launches.
func (r *recorder) name(id string) string {
	h := hmac.New(sha256.New, r.key)
	io.WriteString(h, id)
	return fmt.Sprintf("id-%x", h.Sum(nil)[:6])
}

func words(s string) string {
	out := []string{"text"}
	for _, w := range testWords {
		if strings.Contains(s, w) {
			out = append(out, w)
		}
	}
	return "<" + strings.Join(out, " ") + ">"
}

// recorded returns the path and the environment to start the Agent at path
// with: itself, or this binary recording it. A test that uses several Agents
// calls it for each before starting any.
func recorded(t *testing.T, path string) (string, []string) {
	t.Helper()
	dir := os.Getenv("AIBO_CONTRACT_CAPTURE")
	if dir == "" {
		return path, nil
	}
	if !filepath.IsAbs(dir) {
		// Tests run in their package's folder: it would end up there.
		t.Fatal("AIBO_CONTRACT_CAPTURE must be an absolute path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := strings.NewReplacer("/", "-", "#", "-").Replace(t.Name())
	if err := removeLaunches(dir, name); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, name)
	t.Logf("recording to %s-*.jsonl", to)
	return self, []string{teeOf + "=" + path, teeTo + "=" + to, teeKey + "=" + captureKey()}
}

// removeLaunches removes the files launchFile made for name in the run
// before, whose IDs do not match this one's.
func removeLaunches(dir, name string) error {
	old := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `-\d{2,}\.jsonl$`)
	es, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range es {
		if old.MatchString(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// echoing makes this binary an Agent that repeats its input.
const echoing = "AIBO_CONTRACT_ECHO"

// Through the proxy, everything passes both ways, and the copy has it: a file
// for each launch, which name an ID alike.
func TestRecordingPassesOn(t *testing.T) {
	if os.Getenv(echoing) != "" {
		io.Copy(os.Stdout, os.Stdin)
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("AIBO_CONTRACT_CAPTURE", dir)
	stale := filepath.Join(dir, "TestRecordingPassesOn-07.jsonl")
	other := filepath.Join(dir, "TestRecordingPassesOnToo-01.jsonl")
	for _, f := range []string{stale, other} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path, env := recorded(t, self)
	if exists(stale) || !exists(other) {
		t.Error("it must remove its own files of the run before, and no other")
	}
	line := `{"type":"user","uuid":"u","cwd":"/home/x"}` + "\n"
	id := (&recorder{key: []byte(captureKey())}).name("u")
	want := `{"launch":{"agent":"other","args":["\u003carg\u003e"]}}` + "\n" +
		`{"sent":{"type":"user","uuid":"` + id + `"}}` + "\n" + `{"got":{"type":"user","uuid":"` + id + `"}}` + "\n"
	for _, file := range []string{"TestRecordingPassesOn-01.jsonl", "TestRecordingPassesOn-02.jsonl"} {
		cmd := exec.Command(path, "-test.run=^TestRecordingPassesOn$")
		cmd.Env = append(append(os.Environ(), echoing+"=1"), env...)
		cmd.Stdin = strings.NewReader(line)
		out, err := cmd.Output()
		if err != nil || string(out) != line {
			t.Errorf("passed on %q, %v", out, err)
		}
		if kept, err := os.ReadFile(filepath.Join(dir, file)); string(kept) != want {
			t.Errorf("%s has %s, %v", file, kept, err)
		}
	}
}

// Launches at once record to a file each.
func TestRecordingHasAFileForEachLaunch(t *testing.T) {
	to := filepath.Join(t.TempDir(), "x")
	names := make(chan string, 20)
	var wg sync.WaitGroup
	for range cap(names) {
		wg.Go(func() {
			f, err := launchFile(to)
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			names <- f.Name()
		})
	}
	wg.Wait()
	close(names)
	seen := map[string]bool{}
	for n := range names {
		if seen[n] {
			t.Errorf("%s is used twice", n)
		}
		seen[n] = true
	}
}

// Where a fork begins is the same ID in the files of both sessions, on the
// command line of Claude Code and in the parameters of Codex.
func TestRecordingTellsWhereAForkBegins(t *testing.T) {
	const key = "k"
	record := func(key string, fn func(*recorder)) string {
		var out bytes.Buffer
		fn(&recorder{to: &out, key: []byte(key)})
		if strings.Contains(out.String(), "secret") {
			t.Errorf("it kept what it must not:\n%s", out.String())
		}
		return out.String()
	}
	id := (&recorder{key: []byte(key)}).name
	check := func(got string, want ...string) {
		t.Helper()
		if got != strings.Join(want, "\n")+"\n" {
			t.Errorf("recorded:\n%s", got)
		}
	}

	check(record(key, func(r *recorder) {
		r.record("got", []byte(`{"type":"assistant","uuid":"secret-end","session_id":"secret-s"}`))
	}), `{"got":{"session_id":"`+id("secret-s")+`","type":"assistant","uuid":"`+id("secret-end")+`"}}`)
	check(record(key, func(r *recorder) {
		r.launch("/secret/claude.exe", []string{"-p", "--model", "secret", "--resume", "secret-s", "--resume-session-at", "secret-end", "--fork-session",
			"--mcp-config", `{"secret":1}`, "--add-dir", "/secret", "--secret", "--settings=secret"})
	}), `{"launch":{"agent":"claude","args":["-p","--model","\u003carg\u003e","--resume","`+id("secret-s")+`","--resume-session-at","`+id("secret-end")+`","--fork-session",`+
		`"--mcp-config","\u003carg\u003e","--add-dir","\u003carg\u003e","\u003carg\u003e","\u003carg\u003e"]}}`)

	check(record(key, func(r *recorder) {
		r.record("got", []byte(`{"method":"turn/completed","params":{"threadId":"secret-t","turn":{"id":"secret-1","status":"completed"}}}`))
	}), `{"got":{"method":"turn/completed","params":{"threadId":"`+id("secret-t")+`","turn":{"id":"`+id("secret-1")+`","status":"completed"}}}}`)
	check(record(key, func(r *recorder) {
		r.record("sent", []byte(`{"id":4,"method":"thread/fork","params":{"threadId":"secret-t","lastTurnId":"secret-1","cwd":"secret","config":{"mcp_servers":{"aibo":{"url":"secret","http_headers":{"Authorization":"Bearer secret"}}}}}}`))
		r.record("got", []byte(`{"id":4,"result":{"thread":{"id":"secret-f","path":"secret","turns":[{"id":"secret-1","status":"completed"}]},"sandbox":{"type":"readOnly","writableRoots":["secret"]}}}`))
	}), `{"sent":{"id":4,"method":"thread/fork","params":{"lastTurnId":"`+id("secret-1")+`","threadId":"`+id("secret-t")+`"}}}`,
		`{"got":{"id":4,"result":{"sandbox":{"type":"readOnly"},"thread":{"id":"`+id("secret-f")+`","turns":[{"id":"`+id("secret-1")+`","status":"completed"}]}}}}`)

	if id("secret-1") == (&recorder{key: []byte("another")}).name("secret-1") {
		t.Error("the key makes no difference")
	}
}

// Going back names the message and the turn, and says how many files changed,
// but neither which nor why not.
func TestRecordingTellsWhatGoesBack(t *testing.T) {
	var out bytes.Buffer
	r := &recorder{to: &out, key: []byte("k")}
	for _, line := range []string{
		`{"type":"control_request","request_id":"secret-r","request":{"subtype":"rewind_files","user_message_id":"secret-u","dry_run":true}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"secret-r","response":{"canRewind":true,"filesChanged":["/secret/a","/secret/b"],"insertions":1,"deletions":2,"skippedLinks":0}}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"secret-r","response":{"canRewind":false,"error":"secret"}}}`,
		`{"id":5,"method":"thread/revert","params":{"threadId":"secret-t","beforeTurnId":"secret-2"}}`,
		`{"id":5,"result":{"thread":{"id":"secret-t","historyMode":"paginated","path":"secret","turns":[{"id":"secret-1"}]}}}`,
	} {
		r.record("got", []byte(line))
	}
	want := `{"got":{"request":{"dry_run":true,"subtype":"rewind_files","user_message_id":"` + r.name("secret-u") + `"},"request_id":"` + r.name("secret-r") + `","type":"control_request"}}
{"got":{"response":{"request_id":"` + r.name("secret-r") + `","response":{"canRewind":true,"deletions":2,"filesChanged":2,"insertions":1,"skippedLinks":0},"subtype":"success"},"type":"control_response"}}
{"got":{"response":{"request_id":"` + r.name("secret-r") + `","response":{"canRewind":false},"subtype":"success"},"type":"control_response"}}
{"got":{"id":5,"method":"thread/revert","params":{"beforeTurnId":"` + r.name("secret-2") + `","threadId":"` + r.name("secret-t") + `"}}}
{"got":{"id":5,"result":{"thread":{"historyMode":"paginated","id":"` + r.name("secret-t") + `","turns":[{"id":"` + r.name("secret-1") + `"}]}}}}
`
	if out.String() != want {
		t.Errorf("recorded:\n%s\nwant:\n%s", out.String(), want)
	}
}

// The copy holds nothing but what is listed, whatever comes.
func TestRecordingLeavesOutTheRest(t *testing.T) {
	var out bytes.Buffer
	r := &recorder{to: &out, key: []byte("k")}
	for _, line := range []string{
		`{"type":"system","subtype":"init","cwd":"C:\\Users\\secret","session_id":"secret","apiKeySource":"secret","tools":["secret"],"uuid":"secret-1"}`,
		`{"type":"user","uuid":"secret-2","isReplay":true,"session_id":"secret","message":{"role":"user","content":[{"type":"text","text":"secret PELICAN"}]}}`,
		`{"type":"assistant","uuid":"secret-2","message":{"content":[{"type":"tool_use","id":"secret-3","name":"secret","input":{"command":"secret","code":"secret","type":"secret"}}]}}`,
		`{"id":3,"method":"turn/steer","params":{"threadId":"secret-4","cwd":"secret","input":[{"type":"text","text":"secret"}]}}`,
		`{"id":3,"error":{"code":-32600,"message":"secret"}}`,
		`{"method":"account/updated","params":{"email":"secret","account":{"id":"secret"}}}`,
		`{"method":"item/agentMessage/delta","params":{"delta":"secret"}}`,
		`{"type":"stream_event","event":{"text":"secret"}}`,
		`secret, not JSON`,
	} {
		r.record("got", []byte(line))
	}
	got := out.String()
	if strings.Contains(got, "secret") {
		t.Errorf("it kept what it must not:\n%s", got)
	}
	for _, want := range []string{
		`{"got":{"isReplay":true,"message":{"content":[{"text":"\u003ctext PELICAN\u003e","type":"text"}],"role":"user"},"session_id":"` + r.name("secret") + `","type":"user","uuid":"` + r.name("secret-2") + `"}}`,
		`{"got":{"id":3,"method":"turn/steer","params":{"input":[{"text":"\u003ctext\u003e","type":"text"}],"threadId":"` + r.name("secret-4") + `"}}}`,
		`{"got":{"error":{"code":-32600},"id":3}}`,
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("it lacks %s:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "\n"); n != 6 {
		t.Errorf("%d lines:\n%s", n, got)
	}
}
