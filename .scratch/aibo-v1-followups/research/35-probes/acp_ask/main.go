// Probe (task 35): what an ACP Agent sends when it asks the user a
// question. The client advertises elicitation (form and url) in
// initialize, so an Agent that implements elicitation/create may use it.
//
// One prompt. Agent-to-client requests are logged and answered:
//
//	elicitation/create          accept, each property: its first enum
//	                            value, else "Blue"
//	session/request_permission  the first allow option
//	anything else               -32601
//
// usage: go run main.go OUT.jsonl WORKDIR AGENT [AGENT ARGS...]   (e.g. opencode acp)
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const prompt = `Ask me, with your tool for asking the user questions (not in plain text), two questions: "Which color do you prefer?" with options Red and Blue, and "Which pet do you have?" with options Cat, Dog and Fish. Do not use any other tool and do not read files. After the tool returns, reply with one line per question saying the answer you received (or "none"), and name the tool you used.`

func main() {
	out, dir := os.Args[1], os.Args[2]
	log, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer log.Close()
	cmd := exec.Command(os.Args[3], os.Args[4:]...)
	cmd.Dir = dir
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	var mu sync.Mutex
	send := func(v map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		v["jsonrpc"] = "2.0"
		b, _ := json.Marshal(v)
		fmt.Fprintf(log, ">> %s\n", b)
		stdin.Write(append(b, '\n'))
	}
	results := map[int]chan json.RawMessage{}
	n := 0
	call := func(method string, params any, timeout time.Duration) json.RawMessage {
		mu.Lock()
		n++
		id := n
		ch := make(chan json.RawMessage, 1)
		results[id] = ch
		mu.Unlock()
		send(map[string]any{"id": id, "method": method, "params": params})
		select {
		case r := <-ch:
			return r
		case <-time.After(timeout):
			fmt.Println("timeout:", method)
			return nil
		}
	}
	var text strings.Builder
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			line := sc.Text()
			fmt.Fprintln(log, line)
			var m struct {
				ID     *json.RawMessage `json:"id"`
				Method string           `json:"method"`
				Params json.RawMessage  `json:"params"`
				Result json.RawMessage  `json:"result"`
				Error  json.RawMessage  `json:"error"`
			}
			if json.Unmarshal([]byte(line), &m) != nil {
				continue
			}
			switch {
			case m.ID != nil && m.Method == "":
				var id int
				json.Unmarshal(*m.ID, &id)
				mu.Lock()
				ch := results[id]
				mu.Unlock()
				if m.Error != nil {
					fmt.Printf("error: %s\n", m.Error)
				}
				if ch != nil {
					ch <- m.Result
				}
			case m.ID != nil:
				fmt.Printf("agent request %s\n  params: %s\n", m.Method, m.Params)
				send(reply(*m.ID, m.Method, m.Params))
			case m.Method == "session/update":
				var p struct {
					Update struct {
						Kind    string `json:"sessionUpdate"`
						Content struct {
							Text string `json:"text"`
						} `json:"content"`
						Title  string          `json:"title"`
						Status string          `json:"status"`
						Raw    json.RawMessage `json:"rawInput"`
					} `json:"update"`
				}
				json.Unmarshal(m.Params, &p)
				switch p.Update.Kind {
				case "agent_message_chunk":
					text.WriteString(p.Update.Content.Text)
				case "tool_call", "tool_call_update":
					fmt.Printf("%s %q %s %s\n", p.Update.Kind, p.Update.Title, p.Update.Status, p.Update.Raw)
				}
			}
		}
	}()

	init := call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{
		"elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}},
	}}, 60*time.Second)
	fmt.Printf("initialize: %.600s\n", init)
	var s struct {
		SessionID string `json:"sessionId"`
	}
	json.Unmarshal(call("session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, 60*time.Second), &s)
	r := call("session/prompt", map[string]any{"sessionId": s.SessionID, "prompt": []any{map[string]any{"type": "text", "text": prompt}}}, 3*time.Minute)
	fmt.Printf("prompt result: %s\nagent text: %s\n", r, text.String())
	stdin.Close()
	cmd.Process.Kill()
}

func reply(id json.RawMessage, method string, params json.RawMessage) map[string]any {
	switch method {
	case "elicitation/create":
		var p struct {
			Schema struct {
				Properties map[string]struct {
					Enum []any `json:"enum"`
				} `json:"properties"`
			} `json:"requestedSchema"`
		}
		json.Unmarshal(params, &p)
		content := map[string]any{}
		for k, v := range p.Schema.Properties {
			if len(v.Enum) > 0 {
				content[k] = v.Enum[0]
			} else {
				content[k] = "Blue"
			}
		}
		return map[string]any{"id": id, "result": map[string]any{"action": "accept", "content": content}}
	case "session/request_permission":
		var p struct {
			Options []struct {
				ID   string `json:"optionId"`
				Kind string `json:"kind"`
			} `json:"options"`
		}
		json.Unmarshal(params, &p)
		for _, o := range p.Options {
			if strings.HasPrefix(o.Kind, "allow") {
				return map[string]any{"id": id, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o.ID}}}
			}
		}
		return map[string]any{"id": id, "result": map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}}
	}
	return map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "method not supported"}}
}
