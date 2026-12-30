package contract

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Recording what aibo and an Agent say to each other: with
// AIBO_CONTRACT_CAPTURE=<dir>, the tests start the Agent through this test
// binary, which passes everything on and keeps a reduced copy (reduce).

// The environment that makes this binary the proxy of the Agent at teeOf,
// recording to the file teeTo.
const (
	teeOf = "AIBO_CONTRACT_TEE_OF"
	teeTo = "AIBO_CONTRACT_TEE_TO"
)

func TestMain(m *testing.M) {
	if path := os.Getenv(teeOf); path != "" {
		os.Exit(tee(path, os.Getenv(teeTo)))
	}
	os.Exit(m.Run())
}

// tee runs the Agent at path with this process's arguments, input and
// output, and returns its exit code.
func tee(path, to string) int {
	f, err := os.OpenFile(to, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer f.Close()
	os.Unsetenv(teeOf)
	os.Unsetenv(teeTo)
	rec := &recorder{to: f, ids: map[string]string{}}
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

// recorder writes the reduced lines of both directions, in the order they
// passed, and numbers the IDs in them.
type recorder struct {
	mu  sync.Mutex
	to  io.Writer
	ids map[string]string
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
	b, _ := json.Marshal(map[string]any{dir: out})
	r.to.Write(append(b, '\n'))
}

// What the copy keeps: containers are looked into, IDs numbered, plain
// values kept, and of text only that it was there, and the words of the
// tests in it. Everything else, as paths, settings, accounts and commands,
// is left out.
var (
	keptContainers = set("message", "content", "request", "response", "params", "result", "item", "turn", "thread", "error", "input")
	keptIDs        = set("id", "uuid", "request_id", "message_uuid", "threadId", "turnId", "expectedTurnId", "clientUserMessageId", "clientId", "tool_use_id")
	keptValues     = set("type", "subtype", "role", "method", "status", "priority", "isReplay", "is_error", "terminal_reason", "stop_reason", "cancelled", "code", "still_queued")
	keptText       = set("text", "content")
	testWords      = []string{"ALPHA", "PELICAN", "WALRUS", "OTTER"}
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
			switch {
			case isText && keptIDs[k]:
				out[k] = r.number(s)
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

// number names an ID by when it first came, so that lines about the same
// thing still say so.
func (r *recorder) number(id string) string {
	if r.ids[id] == "" {
		r.ids[id] = fmt.Sprintf("id-%d", len(r.ids)+1)
	}
	return r.ids[id]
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
// with: itself, or this binary recording it.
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
	to := filepath.Join(dir, strings.NewReplacer("/", "-", "#", "-").Replace(t.Name())+".jsonl")
	os.Remove(to) // of the run before: this one is whole
	t.Logf("recording to %s", to)
	return self, []string{teeOf + "=" + path, teeTo + "=" + to}
}

// echoing makes this binary an Agent that repeats its input.
const echoing = "AIBO_CONTRACT_ECHO"

// Through the proxy, everything passes both ways, and the copy has it.
func TestRecordingPassesOn(t *testing.T) {
	if os.Getenv(echoing) != "" {
		io.Copy(os.Stdout, os.Stdin)
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "copy.jsonl")
	cmd := exec.Command(self, "-test.run=^TestRecordingPassesOn$")
	cmd.Env = append(os.Environ(), echoing+"=1", teeOf+"="+self, teeTo+"="+to)
	line := `{"type":"user","uuid":"u","cwd":"/home/x"}` + "\n"
	cmd.Stdin = strings.NewReader(line)
	out, err := cmd.Output()
	if err != nil || string(out) != line {
		t.Errorf("passed on %q, %v", out, err)
	}
	kept, _ := os.ReadFile(to)
	if want := `{"sent":{"type":"user","uuid":"id-1"}}` + "\n" + `{"got":{"type":"user","uuid":"id-1"}}` + "\n"; string(kept) != want {
		t.Errorf("kept %s", kept)
	}
}

// The copy holds nothing but what is listed, whatever comes.
func TestRecordingLeavesOutTheRest(t *testing.T) {
	var out bytes.Buffer
	r := &recorder{to: &out, ids: map[string]string{}}
	for _, line := range []string{
		`{"type":"system","subtype":"init","cwd":"C:\\Users\\secret","session_id":"secret","apiKeySource":"secret","tools":["secret"],"uuid":"secret-1"}`,
		`{"type":"user","uuid":"secret-2","isReplay":true,"session_id":"secret","message":{"role":"user","content":[{"type":"text","text":"secret PELICAN"}]}}`,
		`{"type":"assistant","uuid":"secret-2","message":{"content":[{"type":"tool_use","id":"secret-3","name":"secret","input":{"command":"secret"}}]}}`,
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
		`{"got":{"isReplay":true,"message":{"content":[{"text":"\u003ctext PELICAN\u003e","type":"text"}],"role":"user"},"type":"user","uuid":"id-2"}}`,
		`{"got":{"id":3,"method":"turn/steer","params":{"input":[{"text":"\u003ctext\u003e","type":"text"}],"threadId":"id-4"}}}`,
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
