package codex

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func started(id, sandbox string, turns ...string) json.RawMessage {
	ts := []map[string]any{}
	for _, t := range turns {
		ts = append(ts, map[string]any{"id": t})
	}
	b, _ := json.Marshal(map[string]any{"thread": map[string]any{"id": id, "turns": ts}, "sandbox": map[string]any{"type": sandbox}})
	return b
}

// A fork names the thread and the last turn to keep, and is refused unless
// it ends there.
func TestFork(t *testing.T) {
	opts := agent.StartOptions{Workspace: "/w", Fork: &agent.ForkPoint{NativeID: "T1", Boundary: "n2"}}
	params, err := startParams(t.Context(), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if m := startMethod(opts, params); m != "thread/fork" || params["threadId"] != "T1" || params["lastTurnId"] != "n2" {
		t.Errorf("%s %v", m, params)
	}
	var read []string // the turns thread/read tells
	sc := newScripted(func(method string, _ json.RawMessage) any {
		if method == "thread/read" {
			return started("T2", "", read...)
		}
		return nil
	})
	for name, c := range map[string]struct {
		answer json.RawMessage
		read   []string
		ok     bool
	}{
		"ends there":        {started("T2", "", "n1", "n2"), nil, true},
		"goes on":           {started("T2", "", "n1", "n2", "n3"), nil, false},
		"told when read":    {started("T2", ""), []string{"n1", "n2"}, true},
		"goes on when read": {started("T2", ""), []string{"n1", "n2", "n3"}, false},
		"never told":        {started("T2", ""), nil, false},
		"the same thread":   {started("T1", "", "n1", "n2"), nil, false},
	} {
		read = c.read
		err := checkStarted(t.Context(), sc.srv, opts, c.answer)
		if (err == nil) != c.ok || err != nil && !errors.Is(err, agent.ErrResumeFailed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A read-only thread starts in the read-only sandbox, asks for nothing, and
// has no MCP server but aibo's.
func TestReadOnlyThread(t *testing.T) {
	var config any = map[string]any{"config": map[string]any{"mcp_servers": map[string]any{"files": map[string]any{"command": "x"}}}}
	sc := newScripted(func(string, json.RawMessage) any { return config })
	opts := agent.StartOptions{Workspace: "/w", ReadOnly: true, Mode: "full-access", MCP: &agent.MCPServer{URL: "u", Token: "t"}}
	params, err := startParams(t.Context(), sc.srv, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(params)
	var p struct {
		Sandbox, ApprovalPolicy string
		Config                  struct {
			Features map[string]bool
			Servers  map[string]struct {
				Enabled *bool
				URL     string
			} `json:"mcp_servers"`
		}
	}
	json.Unmarshal(b, &p)
	if p.Sandbox != "read-only" || p.ApprovalPolicy != "never" {
		t.Errorf("params = %s", b)
	}
	if f := p.Config.Servers["files"]; f.Enabled == nil || *f.Enabled || p.Config.Servers["aibo"].URL != "u" {
		t.Errorf("servers = %s", b)
	}
	for _, f := range []string{"apps", "plugins", "hooks"} {
		if on, ok := p.Config.Features[f]; !ok || on {
			t.Errorf("%s may run: %s", f, b)
		}
	}
	// Not known which servers there are: it does not start.
	config = map[string]any{}
	if _, err := startParams(t.Context(), sc.srv, opts); !errors.Is(err, agent.ErrStartFailed) {
		t.Errorf("without the configuration: %v", err)
	}
	if err := checkStarted(t.Context(), sc.srv, opts, started("T2", "readOnly")); err != nil {
		t.Error(err)
	}
	if err := checkStarted(t.Context(), sc.srv, opts, started("T2", "workspaceWrite")); !errors.Is(err, agent.ErrStartFailed) {
		t.Errorf("in a sandbox that writes: %v", err)
	}
}

// What a read-only thread asks for is turned down, and nobody is asked.
func TestReadOnlyRefuses(t *testing.T) {
	sc := newScripted(func(string, json.RawMessage) any { return nil })
	s := newTestSession(sc)
	s.readOnly, s.running = true, true
	s.rules = []agent.Rule{commandRule("rm x")}
	params := json.RawMessage(`{"threadId":"T1","command":"rm x"}`)
	for _, m := range []string{askCommand, askFileChange, askElicitation, askUserInput, "item/permissions/requestApproval"} {
		sc.srv.request(json.RawMessage(`7`), m, params)
	}
	if len(s.events) != 0 || len(s.asks) != 0 {
		t.Errorf("%d events, %d asks", len(s.events), len(s.asks))
	}
	if err := s.SetMode(t.Context(), "full-access"); !errors.Is(err, errReadOnly) {
		t.Errorf("SetMode = %v", err)
	}
}

// The turn's own ID is where a fork after it ends.
func TestTurnBoundary(t *testing.T) {
	evs := newThread().handle("turn/completed", json.RawMessage(`{"turn":{"id":"n1","status":"completed"}}`))
	if e, ok := evs[len(evs)-1].(agent.TurnEnded); !ok || e.Boundary != "n1" {
		t.Errorf("events = %#v", evs)
	}
}
