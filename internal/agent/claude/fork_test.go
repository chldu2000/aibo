package claude

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// A fork resumes the other session up to the message, as a new one.
func TestForkArgs(t *testing.T) {
	line := strings.Join(New("claude").args(agent.StartOptions{Fork: &agent.ForkPoint{NativeID: "s1", Boundary: "u1"}}), " ")
	if !strings.Contains(line, "--resume s1 --resume-session-at u1 --fork-session") {
		t.Errorf("args = %s", line)
	}
	if line := strings.Join(New("claude").args(agent.StartOptions{ResumeID: "s1"}), " "); strings.Contains(line, "--fork-session") {
		t.Errorf("resuming forks: %s", line)
	}
}

// A read-only session has no tool that writes, whatever its mode and rules.
func TestReadOnlyArgs(t *testing.T) {
	args := New("claude").args(agent.StartOptions{ReadOnly: true, Mode: "bypassPermissions",
		Rules: []agent.Rule{{Data: []byte(`{"type":"addRules","rules":[{"toolName":"Bash"}]}`)}},
		MCP:   &agent.MCPServer{URL: "u", Token: "t"}})
	after := func(flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if after("--tools") != "Read,Grep,Glob" || after("--permission-mode") != "dontAsk" || after("--settings") != `{"disableAllHooks":true}` {
		t.Errorf("args = %q", args)
	}
	i := slices.Index(args, "--allowedTools")
	if i < 0 || !slices.Equal(args[i+1:], []string{"mcp__aibo__*"}) {
		t.Errorf("allowed = %q", args[i+1:])
	}
	for _, flag := range []string{"--strict-mcp-config", "--disable-slash-commands"} {
		if !slices.Contains(args, flag) {
			t.Errorf("no %s in %q", flag, args)
		}
	}
	if slices.Contains(args, "--allow-dangerously-skip-permissions") || slices.Contains(args, "bypassPermissions") {
		t.Errorf("its permissions can be skipped: %q", args)
	}
	if err := (&session{readOnly: true}).SetMode(t.Context(), "acceptEdits"); !errors.Is(err, errReadOnly) {
		t.Errorf("SetMode = %v", err)
	}
}

// A turn's boundary is the main conversation's last message, when that is
// the model's.
func TestTurnBoundary(t *testing.T) {
	const (
		text     = `{"type":"assistant","uuid":"u1","message":{"id":"m1","model":"claude-x","content":[{"type":"text","text":"hi"}]}}`
		tool     = `{"type":"assistant","uuid":"u2","message":{"id":"m1","model":"claude-x","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}`
		answer   = `{"type":"user","uuid":"u3","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}}`
		child    = `{"type":"assistant","uuid":"u4","parent_tool_use_id":"t1","message":{"id":"m2","model":"claude-x","content":[{"type":"text","text":"sub"}]}}`
		last     = `{"type":"assistant","uuid":"u5","message":{"id":"m3","model":"claude-x","content":[{"type":"text","text":"done"}]}}`
		made     = `{"type":"assistant","uuid":"u6","message":{"id":"m4","model":"<synthetic>","content":[{"type":"text","text":"API error"}]}}`
		finished = `{"type":"result","subtype":"success"}`
	)
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"a reply":           {[]string{text}, "u1"},
		"after tools":       {[]string{text, tool, child, answer, last}, "u5"},
		"a subagent's last": {[]string{text, child}, "u1"},
		"a result last":     {[]string{text, tool, answer}, ""},
		"made up":           {[]string{text, made}, ""},
		"nothing":           {nil, ""},
	} {
		p := newParser()
		end := func(lines ...string) (out agent.TurnEnded) {
			for _, l := range append(lines, finished) {
				for _, e := range p.line([]byte(l)) {
					if e, ok := e.(agent.TurnEnded); ok {
						out = e
					}
				}
			}
			return out
		}
		if got := end(c.lines...).Boundary; got != c.want {
			t.Errorf("%s: boundary = %q, want %q", name, got, c.want)
		}
		if got := end().Boundary; got != "" {
			t.Errorf("%s: the next turn has it too: %q", name, got)
		}
	}
}
