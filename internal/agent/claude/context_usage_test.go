package claude

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func TestContextUsageFrames(t *testing.T) {
	f, err := os.Open("testdata/context-usage.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := newParser()
	var usage []agent.ContextUsage
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, `"claude-sonnet-5-5": {`) {
			// The probe's two windows have the same size. Give the
			// previous model a different size to test model selection.
			line = strings.Replace(line, `"contextWindow": 1000000`, `"contextWindow": 200000`, 1)
		}
		for _, e := range p.line([]byte(line)) {
			if u, ok := e.(agent.ContextUsage); ok {
				usage = append(usage, u)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	want := []agent.ContextUsage{{Used: 20670}, {Size: 1000000}, {Used: 23649}, {Size: 1000000}}
	if !slices.Equal(usage, want) {
		t.Errorf("usage = %+v, want %+v", usage, want)
	}
}

func TestContextUsageExcludesSubagents(t *testing.T) {
	p := newParser()
	p.model = "claude-sonnet-5-5"
	children := 0
	for _, line := range load(t, "sub").turns[0] {
		var e envelope
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Type != "assistant" || e.ParentToolUseID == "" {
			continue
		}
		// This older capture omits assistant usage. Give its child
		// messages usage in the same shape as the newer capture.
		var m map[string]json.RawMessage
		if err := json.Unmarshal(e.Message, &m); err != nil {
			t.Fatal(err)
		}
		m["usage"] = json.RawMessage(`{"input_tokens": 2, "cache_creation_input_tokens": 11592, "cache_read_input_tokens": 9076}`)
		m["model"] = json.RawMessage(`"claude-haiku-5-5"`)
		var err error
		e.Message, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		children++
		for _, ev := range p.assistant(e, []byte(line)) {
			if _, ok := ev.(agent.ContextUsage); ok {
				t.Errorf("subagent reported usage: %+v", ev)
			}
		}
	}
	if children == 0 {
		t.Fatal("capture had no subagent assistant frames")
	}
	if p.model != "claude-sonnet-5-5" {
		t.Errorf("subagent changed the main model to %q", p.model)
	}
}
