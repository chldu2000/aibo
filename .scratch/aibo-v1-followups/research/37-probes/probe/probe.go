// Package probe adapts ticket 35's stdio probe for multiple turns and reply variants.
package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const model = "gpt-6.2-sol"
const effort = "low"

const ask = `Use request_user_input exactly once. Ask these two questions: color (header Color, "Which color?", options Red and Blue), and pets (header Pets, "Which pet?", options Cat and Dog). Do not read files or call any other tool. Then quote the exact tool result or error verbatim, including empty data. If the tool is unavailable, say TOOL_UNAVAILABLE and stop.`

const plan = `Plan a tiny CLI that prints Hello or Hola based on a language flag. Use only information in this prompt. Do not ask questions or implement. Finish with the formal proposed plan containing two implementation steps and one test.`

const secret = `Test the request_user_input UI with synthetic data. Use request_user_input exactly once to ask "How should the user supply the synthetic test passphrase?" (id demo, header Test, isSecret true, options "Enter placeholder" and "Skip"). The client will decline. Do not ask for real credentials, read files or call other tools. After the tool returns say only DONE.`

type object = map[string]any

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type client struct {
	ctx      context.Context
	stdin    io.Writer
	log      io.Writer
	mu       sync.Mutex
	in       chan message
	readDone chan error
	readErr  error
	next     int
}

var sensitive = []*regexp.Regexp{
	regexp.MustCompile(`(?i)[a-z0-9.!#$%&'*+/=?^_\x60{|}~-]+@[a-z0-9.-]+\.[a-z]{2,}`),
	regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{12,}|eyJ[a-z0-9_=-]+\.[a-z0-9_=-]+\.[a-z0-9_=-]+)`),
	regexp.MustCompile(`(?i)\bBearer +[a-z0-9_./+=-]{12,}`),
}

var credentialField = regexp.MustCompile(`(?i)("(?:token|access_?token|refresh_?token|id_?token|api_?key|authorization|account_?email)"\s*:\s*)"(?:[^"\\]|\\.)*"`)

func (c *client) record(prefix string, line []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	line = credentialField.ReplaceAll(line, []byte(`${1}"[REDACTED]"`))
	for _, pattern := range sensitive {
		line = pattern.ReplaceAll(line, []byte("[REDACTED]"))
	}
	fmt.Fprintf(c.log, "%s%s\n", prefix, line)
}

func (c *client) send(v object) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.record(">> ", line)
	_, err = c.stdin.Write(append(line, '\n'))
	return err
}

func (c *client) receive() (message, error) {
	if c.readErr != nil {
		return message{}, c.readErr
	}
	select {
	case msg, ok := <-c.in:
		if ok {
			return msg, nil
		}
		c.readErr = <-c.readDone
		return message{}, c.readErr
	case <-c.ctx.Done():
		return message{}, c.ctx.Err()
	}
}

func (c *client) request(method string, params object) (string, error) {
	c.next++
	id := c.next
	req := object{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	return fmt.Sprint(id), c.send(req)
}

func (c *client) call(method string, params object) (json.RawMessage, error) {
	id, err := c.request(method, params)
	if err != nil {
		return nil, err
	}
	for {
		m, err := c.receive()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		if string(m.ID) == id && m.Method == "" {
			if len(m.Error) > 0 {
				return nil, fmt.Errorf("%s rejected (see log)", method)
			}
			return m.Result, nil
		}
		if len(m.ID) > 0 && m.Method != "" {
			if err := c.reject(m, -32601, "Probe does not implement "+m.Method); err != nil {
				return nil, err
			}
		}
	}
}

func (c *client) reject(m message, code int, reason string) error {
	return c.send(object{"id": m.ID, "error": object{"code": code, "message": reason}})
}

func (c *client) readStdout(stdout io.Reader) {
	defer close(c.in)
	sc := scanner(stdout)
	for sc.Scan() {
		c.record("", sc.Bytes())
		var msg message
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			c.readDone <- fmt.Errorf("invalid app-server stdout (see log)")
			return
		}
		select {
		case c.in <- msg:
		case <-c.ctx.Done():
			c.readDone <- c.ctx.Err()
			return
		}
	}
	if err := sc.Err(); err != nil {
		c.readDone <- err
		return
	}
	c.readDone <- io.EOF
}

func scanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	return sc
}

func (c *client) captureOutputs(path string, callIDs []string) {
	if path == "" || len(callIDs) == 0 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		c.record("## ", []byte("Rollout unavailable"))
		return
	}
	defer f.Close()
	sc := scanner(f)
	for sc.Scan() {
		var entry struct {
			Type    string
			Payload struct {
				Type   string
				CallID string `json:"call_id"`
				Output json.RawMessage
			}
		}
		if json.Unmarshal(sc.Bytes(), &entry) != nil ||
			entry.Type != "response_item" || entry.Payload.Type != "function_call_output" {
			continue
		}
		for _, id := range callIDs {
			if id == entry.Payload.CallID {
				row, _ := json.Marshal(object{"callId": id, "output": entry.Payload.Output})
				c.record("## rollout function_call_output ", row)
			}
		}
	}
}

func (c *client) turn(threadID, mode, prompt, scenario string) ([]string, error) {
	params := object{"threadId": threadID, "input": []object{{"type": "text", "text": prompt}}}
	if mode != "" {
		params["collaborationMode"] = object{
			"mode": mode, "settings": object{"model": model, "reasoning_effort": effort, "developer_instructions": nil},
		}
	}
	turnRequest, err := c.request("turn/start", params)
	if err != nil {
		return nil, err
	}
	var callIDs []string
	var interruptRequest string
	for {
		m, err := c.receive()
		if err != nil {
			return nil, fmt.Errorf("while waiting for turn: %w", err)
		}
		switch {
		case m.Method == "" && (string(m.ID) == turnRequest || string(m.ID) == interruptRequest):
			if len(m.Error) > 0 {
				return nil, fmt.Errorf("turn RPC rejected (see log)")
			}
		case m.Method == "turn/completed":
			var completed struct {
				Turn struct{ Status string }
			}
			if err := json.Unmarshal(m.Params, &completed); err != nil {
				return nil, err
			}
			fmt.Printf("%s mode=%q: turn %s, %d question request(s)\n", scenario, mode, completed.Turn.Status, len(callIDs))
			want := "completed"
			if scenario == "interrupt" || scenario == "settings" {
				want = "interrupted"
			}
			if completed.Turn.Status != want {
				return callIDs, fmt.Errorf("unexpected turn status %q (see log)", completed.Turn.Status)
			}
			if scenario != "lifecycle" && scenario != "settings" && len(callIDs) == 0 {
				return nil, fmt.Errorf("model did not ask a question (see log)")
			}
			return callIDs, nil
		case m.Method == "error":
			var p struct {
				WillRetry bool
				Error     struct{ Message string }
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				return callIDs, err
			}
			// Codex can wait indefinitely for the network after stream retries.
			if p.WillRetry && p.Error.Message == "Reconnecting... waiting for network" && len(callIDs) == 0 {
				return callIDs, fmt.Errorf("model transport unavailable before tool call (see log)")
			}
		case scenario == "settings" && m.Method == "item/completed" && interruptRequest == "":
			var p struct {
				TurnID string
				Item   struct{ Type string }
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				return nil, err
			}
			if p.Item.Type == "userMessage" {
				interruptRequest, err = c.request("turn/interrupt", object{"threadId": threadID, "turnId": p.TurnID})
				if err != nil {
					return nil, err
				}
			}
		case m.Method == "item/tool/requestUserInput":
			var p struct {
				TurnID, ItemID string
				Questions      []struct{ ID string }
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				return nil, err
			}
			callIDs = append(callIDs, p.ItemID)
			switch scenario {
			case "interrupt":
				// Leave the server request pending long enough to observe blocking.
				select {
				case <-time.After(2 * time.Second):
				case <-c.ctx.Done():
					return nil, c.ctx.Err()
				}
				interruptRequest, err = c.request("turn/interrupt", object{"threadId": threadID, "turnId": p.TurnID})
			case "rpc_error":
				err = c.reject(m, -32000, "Probe: user declined to answer")
			default:
				answers := object{}
				for _, q := range p.Questions {
					switch scenario {
					case "empty_lists":
						answers[q.ID] = object{"answers": []string{}}
					case "lifecycle":
						answers[q.ID] = object{"answers": []string{"Blue"}}
					}
				}
				err = c.send(object{"id": m.ID, "result": object{"answers": answers}})
			}
			if err != nil {
				return nil, err
			}
		case m.Method != "" && len(m.ID) > 0:
			if err := c.reject(m, -32601, "Probe does not implement "+m.Method); err != nil {
				return nil, err
			}
		}
	}
}

func (c *client) exercise(dir, scenario string) error {
	if _, err := c.call("initialize", object{
		"clientInfo":   object{"name": "aibo-probe", "version": "37"},
		"capabilities": object{"experimentalApi": true},
	}); err != nil {
		return err
	}
	if err := c.send(object{"method": "initialized"}); err != nil {
		return err
	}
	if scenario == "lifecycle" || scenario == "settings" {
		// Record the server's rejection of a missing params envelope as well.
		c.call("collaborationMode/list", nil)
		if _, err := c.call("collaborationMode/list", object{}); err != nil {
			return err
		}
	}
	result, err := c.call("thread/start", object{
		"cwd": dir, "model": model, "sandbox": "read-only", "approvalPolicy": "never",
	})
	if err != nil {
		return err
	}
	var th struct{ Thread struct{ ID, Path string } }
	if err := json.Unmarshal(result, &th); err != nil {
		return err
	}
	id := th.Thread.ID
	if id == "" {
		return fmt.Errorf("thread/start returned no thread ID")
	}
	if scenario == "lifecycle" || scenario == "settings" {
		initial, omitted, next := plan, ask, "First, if request_user_input is available, use it once. Otherwise, track two implementation steps with update_plan and say TOOL_UNAVAILABLE followed by the first implementation step. Do not read or write files."
		if scenario == "settings" {
			initial, omitted, next = "Say PLAN.", "Say OMITTED.", "Say DEFAULT."
		}
		_, planErr := c.turn(id, "plan", initial, scenario)
		if planErr != nil {
			return planErr
		}
		if _, err := c.call("thread/read", object{"threadId": id, "includeTurns": true}); err != nil {
			return err
		}
		_, omittedModeErr := c.turn(id, "", omitted, scenario)
		_, resumeErr := c.call("thread/resume", object{"threadId": id})
		_, defaultErr := c.turn(id, "default", next, scenario)
		_, defaultResumeErr := c.call("thread/resume", object{"threadId": id})
		return errors.Join(omittedModeErr, resumeErr, defaultErr, defaultResumeErr)
	}
	prompt := ask
	if scenario == "secret" {
		prompt = secret
	}
	callIDs, err := c.turn(id, "plan", prompt, scenario)
	_, readErr := c.call("thread/read", object{"threadId": id, "includeTurns": true})
	c.captureOutputs(th.Thread.Path, callIDs)
	return errors.Join(err, readErr)
}

func run(scenario, executable, output string) error {
	dir, err := os.MkdirTemp("", "aibo-codex-37-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	log, err := os.Create(output)
	if err != nil {
		return err
	}
	defer log.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, executable, "app-server", "-c", "model_reasoning_effort="+effort, "--disable", "default_mode_request_user_input")
	cmd.Dir = dir
	cmd.Env = os.Environ()
	if os.Getenv("CODEX_HOME") == "" && os.Getenv("USERPROFILE") != "" {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+filepath.Join(os.Getenv("USERPROFILE"), ".codex"))
	}
	cmd.Env = append(cmd.Env, "RUST_LOG=warn")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	c := &client{ctx: ctx, stdin: stdin, log: log, in: make(chan message, 1024), readDone: make(chan error, 1)}
	if err := cmd.Start(); err != nil {
		c.record("!! ", []byte(err.Error()))
		return err
	}
	var readers sync.WaitGroup
	readers.Go(func() { c.readStdout(stdout) })
	readers.Go(func() {
		sc := scanner(stderr)
		for sc.Scan() {
			// Strip the CLI's carriage returns so each diagnostic has one log line.
			c.record("!! ", bytes.ReplaceAll(sc.Bytes(), []byte{'\r'}, nil))
		}
	})
	err = c.exercise(dir, scenario)
	stdin.Close()
	select {
	case <-time.After(700 * time.Millisecond):
	case <-ctx.Done():
	}
	cancel()
	readers.Wait()
	cmd.Wait()
	return err
}

// Main takes the log path and optionally an explicit path to the native executable.
func Main(scenario string) {
	if len(os.Args) < 2 || len(os.Args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: go run <probe-dir> OUT.jsonl [CODEX_EXE]")
		os.Exit(2)
	}
	executable := "codex"
	if len(os.Args) == 3 {
		executable = os.Args[2]
	}
	if strings.HasSuffix(strings.ToLower(executable), ".cmd") {
		fmt.Fprintln(os.Stderr, "pass the native codex.exe path")
		os.Exit(2)
	}
	if err := run(scenario, executable, os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
