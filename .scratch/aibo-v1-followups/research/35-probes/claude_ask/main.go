// Probe (task 35): how AskUserQuestion comes through Claude Code's
// -p stream-json control protocol, and what answer it accepts.
//
// One haiku turn per run. Claude is asked to put two questions (one
// single-select, one multi-select) with AskUserQuestion, then to repeat
// the answers it got. The can_use_tool request is answered by scenario:
//
//	answers  allow, updatedInput = input + answers{question: label(s)}
//	plain    allow, updatedInput = input unchanged (aibo today)
//	deny     deny with a message
//	other    as answers, but with free text in place of the options
//
// usage: go run main.go OUT.jsonl WORKDIR SCENARIO [CLAUDE ARGS...]
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const prompt = `Use the AskUserQuestion tool exactly once, with two questions:
1. header "Color", question "Which color do you prefer?", single select, options "Red" and "Blue".
2. header "Pets", question "Which pets do you have?", multiSelect true, options "Cat", "Dog" and "Fish".
Do not use any other tool. After the tool returns, reply with the tool result verbatim, then one line per question saying the answer you received (or "none").`

func main() {
	out, dir, scenario := os.Args[1], os.Args[2], os.Args[3]
	log, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer log.Close()

	cmd := exec.Command("claude", append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio", "--model", "haiku"}, os.Args[4:]...)...)
	cmd.Dir = dir
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(log, ">> %s\n", b)
		stdin.Write(append(b, '\n'))
	}
	send(map[string]any{"type": "control_request", "request_id": "init", "request": map[string]any{"subtype": "initialize"}})
	send(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": prompt}})

	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			line := sc.Text()
			fmt.Fprintln(log, line)
			var d struct {
				Type      string          `json:"type"`
				RequestID string          `json:"request_id"`
				Request   json.RawMessage `json:"request"`
				Subtype   string          `json:"subtype"`
				Result    string          `json:"result"`
				Cost      float64         `json:"total_cost_usd"`
				Message   struct {
					Content []struct {
						Type    string          `json:"type"`
						Text    string          `json:"text"`
						Name    string          `json:"name"`
						Content json.RawMessage `json:"content"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(line), &d) != nil {
				continue
			}
			switch d.Type {
			case "control_request":
				var r struct {
					Subtype  string                     `json:"subtype"`
					ToolName string                     `json:"tool_name"`
					Input    map[string]json.RawMessage `json:"input"`
				}
				json.Unmarshal(d.Request, &r)
				fmt.Printf("control_request %s %s\n  request: %s\n", r.Subtype, r.ToolName, d.Request)
				send(map[string]any{"type": "control_response", "response": map[string]any{
					"subtype": "success", "request_id": d.RequestID, "response": answer(scenario, r.ToolName, r.Input)}})
			case "user":
				for _, c := range d.Message.Content {
					if c.Type == "tool_result" {
						fmt.Printf("tool_result: %s\n", c.Content)
					}
				}
			case "assistant":
				for _, c := range d.Message.Content {
					if c.Type == "text" {
						fmt.Printf("assistant: %s\n", c.Text)
					} else if c.Type == "tool_use" {
						fmt.Printf("tool_use: %s\n", c.Name)
					}
				}
			case "result":
				fmt.Printf("result: %s cost=%.4f\n", d.Subtype, d.Cost)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Minute):
		fmt.Println("timeout")
	}
	stdin.Close()
	cmd.Process.Kill()
}

func answer(scenario, tool string, input map[string]json.RawMessage) map[string]any {
	if tool != "AskUserQuestion" {
		return map[string]any{"behavior": "deny", "message": "probe: only AskUserQuestion is allowed"}
	}
	switch scenario {
	case "deny":
		return map[string]any{"behavior": "deny", "message": "The user declined to answer."}
	case "plain":
		return map[string]any{"behavior": "allow", "updatedInput": input}
	}
	var qs []struct {
		Question    string `json:"question"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			Label string `json:"label"`
		} `json:"options"`
	}
	json.Unmarshal(input["questions"], &qs)
	answers := map[string]string{}
	for _, q := range qs {
		var picked []string
		for i, o := range q.Options {
			// Single: the second option; multi: the first and last.
			if (!q.MultiSelect && i == 1) || (q.MultiSelect && (i == 0 || i == len(q.Options)-1)) {
				picked = append(picked, o.Label)
			}
		}
		answers[q.Question] = strings.Join(picked, ", ")
		if scenario == "other" {
			// Typed by the user in place of the options.
			if q.MultiSelect {
				answers[q.Question] = "Cat, a parrot named Kiwi"
			} else {
				answers[q.Question] = "Green, like moss"
			}
		}
	}
	in := map[string]any{}
	for k, v := range input {
		in[k] = v
	}
	in["answers"] = answers
	return map[string]any{"behavior": "allow", "updatedInput": in}
}
