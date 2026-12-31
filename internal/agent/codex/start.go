package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
)

// How a thread starts: its parameters, and what a fork and a read-only
// thread must show before they are used.

// ForksAtTurns: thread/fork keeps the turns up to the one named
// (lastTurnId).
func (a *Agent) ForksAtTurns() bool { return true }

// EnforcesReadOnly: the read-only sandbox, with nobody to lift it.
func (a *Agent) EnforcesReadOnly() bool { return true }

// caller calls a method of the app-server.
type caller interface {
	call(ctx context.Context, method string, params, out any) error
}

// readOnlyPreset is what a read-only thread runs with: the sandbox lets it
// change nothing, and no request can lift that. It is no mode to choose.
var readOnlyPreset = preset{sandbox: "read-only", policy: "never", reviewer: "user"}

var errReadOnly = errors.New("the thread is read-only")

// refuse turns down a request of a read-only thread, which asks nobody.
func (s *session) refuse(rpcID json.RawMessage, method string) {
	switch method {
	case askCommand, askFileChange:
		s.sendAnswer(rpcID, map[string]any{"decision": "decline"})
	case askElicitation:
		s.sendAnswer(rpcID, agent.ElicitationResult{Action: "decline"})
	case askUserInput:
		s.sendAnswer(rpcID, userInputResponse(nil))
	default:
		s.srv.send(map[string]any{"id": rpcID, "error": map[string]any{"code": -32601, "message": errReadOnly.Error()}})
	}
}

// startParams are the settings a thread starts, resumes or forks with.
func startParams(ctx context.Context, srv caller, opts agent.StartOptions) (map[string]any, error) {
	params := map[string]any{"cwd": opts.Workspace}
	// No mode is the default preset, Ask for approval: not Codex's own
	// default, which the project's trust decides (Read only in a folder
	// Codex does not trust).
	p, ok := presetOf(opts.Mode)
	if !ok {
		p, _ = presetOf(defaultPreset)
	}
	servers, config := map[string]any{}, map[string]any{}
	if opts.ReadOnly {
		p = readOnlyPreset
		var err error
		if servers, err = othersOff(ctx, srv, opts.Workspace); err != nil {
			return nil, err
		}
		// Apps, plugins and hooks run outside the sandbox.
		config["features"] = map[string]any{"apps": false, "plugins": false, "hooks": false}
	}
	params["sandbox"], params["approvalPolicy"], params["approvalsReviewer"] = p.sandbox, p.policy, p.reviewer
	if opts.Model != "" {
		params["model"] = opts.Model
	}
	if opts.MCP != nil {
		// This thread's alone: its token in its headers, which a thread's
		// config keeps apart from the other threads'. Its tools need no
		// approval.
		servers["aibo"] = map[string]any{
			"url":                         opts.MCP.URL,
			"http_headers":                map[string]string{"Authorization": "Bearer " + opts.MCP.Token},
			"default_tools_approval_mode": "approve",
		}
	}
	if len(servers) > 0 {
		config["mcp_servers"] = servers
	}
	if len(config) > 0 {
		params["config"] = config
	}
	return params, nil
}

// othersOff turns off the MCP servers the user configured, whose tools the
// sandbox does not hold.
func othersOff(ctx context.Context, srv caller, cwd string) (map[string]any, error) {
	var res struct {
		Config *struct {
			MCPServers map[string]json.RawMessage `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := srv.call(ctx, "config/read", map[string]any{"cwd": cwd, "includeLayers": false}, &res); err != nil {
		return nil, fmt.Errorf("%w: config/read: %w", agent.ErrStartFailed, err)
	}
	if res.Config == nil {
		return nil, fmt.Errorf("%w: config/read told no configuration", agent.ErrStartFailed)
	}
	off := map[string]any{}
	for name := range res.Config.MCPServers {
		off[name] = map[string]any{"enabled": false}
	}
	return off, nil
}

// startMethod is the call that starts opts' thread; it adds to params what
// names the thread it comes from.
func startMethod(opts agent.StartOptions, params map[string]any) string {
	switch {
	case opts.Fork != nil:
		params["threadId"], params["lastTurnId"] = opts.Fork.NativeID, opts.Fork.Boundary
		params["deferGoalContinuation"] = true // until openGoal dropped it
		return "thread/fork"
	case opts.ResumeID != "":
		params["threadId"] = opts.ResumeID
		return "thread/resume"
	}
	return "thread/start"
}

// turnIDs are the turns a thread is told with.
type turnIDs []struct {
	ID string `json:"id"`
}

// checkStarted reads what Codex answered to starting a thread: an error
// when a fork does not end at the turn asked for, or a read-only thread
// may write.
func checkStarted(ctx context.Context, srv caller, opts agent.StartOptions, raw json.RawMessage) error {
	var res struct {
		Thread struct {
			ID    string  `json:"id"`
			Turns turnIDs `json:"turns"`
		} `json:"thread"`
		Sandbox struct {
			Type string `json:"type"`
		} `json:"sandbox"`
	}
	json.Unmarshal(raw, &res)
	if opts.ReadOnly && res.Sandbox.Type != sandboxTypes[readOnlyPreset.sandbox] {
		return fmt.Errorf("%w: Codex started the thread in the sandbox %q, not read-only", agent.ErrStartFailed, res.Sandbox.Type)
	}
	if opts.Fork == nil {
		return nil
	}
	if res.Thread.ID == "" || res.Thread.ID == opts.Fork.NativeID {
		return fmt.Errorf("%w: Codex made no new thread", agent.ErrResumeFailed)
	}
	turns := res.Thread.Turns
	if len(turns) == 0 {
		var read struct {
			Thread struct {
				Turns turnIDs `json:"turns"`
			} `json:"thread"`
		}
		if err := srv.call(ctx, "thread/read", map[string]any{"threadId": res.Thread.ID, "includeTurns": true}, &read); err != nil {
			return fmt.Errorf("%w: thread/read: %v", agent.ErrResumeFailed, err)
		}
		turns = read.Thread.Turns
	}
	if len(turns) == 0 || turns[len(turns)-1].ID != opts.Fork.Boundary {
		return fmt.Errorf("%w: the fork does not end at the turn asked for", agent.ErrResumeFailed)
	}
	return nil
}
