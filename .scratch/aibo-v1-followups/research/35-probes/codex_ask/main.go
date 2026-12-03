// Probe (task 35): Codex's request_user_input through the app-server.
//
// One turn per run. Codex is asked to put two questions with its
// request_user_input tool, then to repeat the answers. Scenarios:
//
//	plan          turn/start with collaborationMode plan
//	default       no collaborationMode (what aibo does today)
//	default-flag  as default, the app-server started with
//	              --enable default_mode_request_user_input
//	other         as plan, answering with free text
//
// item/tool/requestUserInput is answered with answers{id: {answers: [...]}}:
// the second option of the first question, the first of the others; free
// text in "other".
//
// usage: go run main.go OUT.jsonl WORKDIR SCENARIO
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

const prompt = `Use your request_user_input tool exactly once, with two questions:
1. id "color", header "Color", question "Which color do you prefer?", options "Red" and "Blue".
2. id "pets", header "Pets", question "Which pet do you have?", options "Cat", "Dog" and "Fish".
Do not use any other tool and do not read any files. After the tool returns, reply with the tool output verbatim, then one line per question saying the answer you received (or "none"). If you have no such tool, say so and stop.`

func main() {
	out, dir, scenario := os.Args[1], os.Args[2], os.Args[3]
	log, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer log.Close()
	args := []string{"app-server"}
	if scenario == "default-flag" {
		args = append(args, "--enable", "default_mode_request_user_input")
	}
	cmd := exec.Command("codex", args...)
	cmd.Dir = dir
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	var mu sync.Mutex
	send := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := json.Marshal(v)
		fmt.Fprintf(log, ">> %s\n", b)
		stdin.Write(append(b, '\n'))
	}
	results := map[int]chan json.RawMessage{}
	n := 0
	call := func(method string, params any) json.RawMessage {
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
		case <-time.After(60 * time.Second):
			fmt.Println("timeout:", method)
			return nil
		}
	}
	done := make(chan struct{})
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
				if ch != nil {
					if m.Error != nil {
						fmt.Printf("error: %s\n", m.Error)
					}
					ch <- m.Result
				}
			case m.ID != nil:
				fmt.Printf("server request %s\n  params: %s\n", m.Method, m.Params)
				if m.Method == "item/tool/requestUserInput" {
					send(map[string]any{"id": m.ID, "result": answer(scenario, m.Params)})
				} else {
					send(map[string]any{"id": m.ID, "result": map[string]any{"decision": "decline"}})
				}
			case m.Method == "item/completed":
				var p struct {
					Item map[string]any `json:"item"`
				}
				json.Unmarshal(m.Params, &p)
				if t := p.Item["type"]; t != "userMessage" && t != "reasoning" {
					b, _ := json.Marshal(p.Item)
					fmt.Printf("item: %s\n", b)
				}
			case m.Method == "turn/completed":
				fmt.Println("turn/completed")
				close(done)
				return
			}
		}
	}()

	call("initialize", map[string]any{"clientInfo": map[string]any{"name": "aibo-probe", "version": "0"}, "capabilities": map[string]any{"experimentalApi": true}})
	send(map[string]any{"method": "initialized"})
	var th struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	json.Unmarshal(call("thread/start", map[string]any{"cwd": dir, "approvalPolicy": "on-request", "sandbox": "read-only"}), &th)
	fmt.Println("thread", th.Thread.ID, "model", th.Model)
	turn := map[string]any{"threadId": th.Thread.ID, "input": []any{map[string]any{"type": "text", "text": prompt}}}
	if scenario == "plan" || scenario == "other" {
		turn["collaborationMode"] = map[string]any{"mode": "plan", "settings": map[string]any{"model": th.Model}}
	}
	call("turn/start", turn)
	select {
	case <-done:
	case <-time.After(4 * time.Minute):
		fmt.Println("timeout")
	}
	stdin.Close()
	cmd.Process.Kill()
}

func answer(scenario string, params json.RawMessage) map[string]any {
	var p struct {
		Questions []struct {
			ID      string `json:"id"`
			Options []struct {
				Label string `json:"label"`
			} `json:"options"`
		} `json:"questions"`
	}
	json.Unmarshal(params, &p)
	answers := map[string]any{}
	for i, q := range p.Questions {
		var a []string
		switch {
		case scenario == "other":
			a = []string{"Green, like moss"}
		case len(q.Options) > 1 && i == 0:
			a = []string{q.Options[1].Label}
		case len(q.Options) > 0:
			a = []string{q.Options[0].Label}
		}
		answers[q.ID] = map[string]any{"answers": a}
	}
	return map[string]any{"answers": answers}
}
