package codex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// thread turns the app-server's notifications about one thread into the
// workbench's events.
//
// Codex's reasoning is an item of its own; its text becomes the thinking
// of the reply that follows it in the turn, or a reply of its own when
// none follows.
type thread struct {
	reasoning   strings.Builder // not yet attached to a reply
	reasoningID string
	replies     map[string]bool // replies started, by item ID
	// files are the file changes started, by item ID, for their
	// approval requests to show.
	files    map[string]item
	commands map[string]string // live command item to its owning turn
	// compacting is set while a compaction asked for runs.
	compacting bool
	// loggedOut is set once the turn found Codex signed out.
	loggedOut bool
}

func newThread() *thread {
	return &thread{replies: map[string]bool{}, files: map[string]item{}, commands: map[string]string{}}
}

// item is the part of a ThreadItem the workbench reads.
type item struct {
	ActivityKind  string `json:"kind"`
	AgentThreadID string `json:"agentThreadId"`
	AgentPath     string `json:"agentPath"`
	Type          string `json:"type"`
	ID            string `json:"id"`
	Text          string `json:"text"`
	// userMessage: clientUserMessageId, as it was given
	ClientID string `json:"clientId"`
	// reasoning
	Summary []string `json:"summary"`
	Content []string `json:"content"`
	// commandExecution
	Command          string  `json:"command"`
	Cwd              string  `json:"cwd"`
	AggregatedOutput *string `json:"aggregatedOutput"`
	ExitCode         *int    `json:"exitCode"`
	Status           string  `json:"status"`
	// fileChange
	Changes []struct {
		Path string `json:"path"`
		Diff string `json:"diff"`
		Kind struct {
			Type string `json:"type"`
			// MovePath is where an update moves the file.
			MovePath *string `json:"move_path"`
		} `json:"kind"`
	} `json:"changes"`
	// mcpToolCall, dynamicToolCall
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	ContentItems []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"contentItems"`
	Success *bool `json:"success"`
	// webSearch
	Query string `json:"query"`
	// collabAgentToolCall
	Prompt string `json:"prompt"`
}

type notification struct {
	ThreadID    string `json:"threadId"`
	Item        item   `json:"item"`
	ItemID      string `json:"itemId"`
	Delta       string `json:"delta"`
	TurnID      string `json:"turnId"`
	Explanation string `json:"explanation"`
	Plan        []struct {
		Step   string `json:"step"`
		Status string `json:"status"`
	} `json:"plan"`
	Turn struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  *struct {
			Message        string          `json:"message"`
			CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
		} `json:"error"`
	} `json:"turn"`
	Error *struct {
		Message           string          `json:"message"`
		CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
		AdditionalDetails string          `json:"additionalDetails"`
	} `json:"error"`
	WillRetry bool `json:"willRetry"`
}

// unauthorized matches an error's info of a 401: Codex signed out.
var unauthorized = regexp.MustCompile(`"httpStatusCode"\s*:\s*401\b`)

// tool is a tool call item's name and input, or ok false for items that
// are not tool calls.
func tool(it item) (name string, input any, ok bool) {
	switch it.Type {
	case "commandExecution":
		return "shell", map[string]any{"command": it.Command, "cwd": it.Cwd}, true
	case "fileChange":
		var paths []string
		for _, c := range it.Changes {
			paths = append(paths, c.Kind.Type+" "+c.Path)
		}
		return "apply_patch", map[string]any{"changes": paths}, true
	case "mcpToolCall":
		return it.Server + "." + it.Tool, it.Arguments, true
	case "dynamicToolCall":
		return it.Tool, it.Arguments, true
	case "webSearch":
		return "web_search", map[string]any{"query": it.Query}, true
	case "collabAgentToolCall":
		return "agent", map[string]any{"prompt": it.Prompt}, true
	case "subAgentActivity":
		if it.ActivityKind == "started" && it.AgentThreadID != "" {
			return "agent", map[string]any{"description": it.AgentPath}, true
		}
	}
	return "", nil, false
}

// result is a finished tool call item's output, and whether it failed.
func result(it item) (string, bool) {
	switch it.Type {
	case "commandExecution":
		out := ""
		if it.AggregatedOutput != nil {
			out = *it.AggregatedOutput
		}
		failed := it.Status == "failed" || it.Status == "declined" || it.ExitCode != nil && *it.ExitCode != 0
		if it.Status == "declined" && out == "" {
			out = commandDeclined
		}
		return out, failed
	case "fileChange":
		var b strings.Builder
		for _, c := range it.Changes {
			b.WriteString(c.Diff)
			if !strings.HasSuffix(c.Diff, "\n") {
				b.WriteString("\n")
			}
		}
		out := b.String()
		if it.Status == "declined" {
			out = editDeclined + "\n" + out
		}
		return out, it.Status == "failed" || it.Status == "declined"
	case "mcpToolCall":
		if it.Error != nil {
			return it.Error.Message, true
		}
		var parts []string
		if it.Result != nil {
			for _, c := range it.Result.Content {
				if c.Type == "text" {
					parts = append(parts, c.Text)
				}
			}
		}
		return strings.Join(parts, "\n"), it.Status == "failed"
	case "dynamicToolCall":
		var parts []string
		for _, c := range it.ContentItems {
			parts = append(parts, c.Text)
		}
		return strings.Join(parts, "\n"), it.Success != nil && !*it.Success
	}
	return "", it.Status == "failed"
}

// handle maps one notification of the thread to events.
func (t *thread) handle(method string, params json.RawMessage) []agent.Event {
	var n notification
	if json.Unmarshal(params, &n) != nil {
		return nil
	}
	switch method {
	case "thread/tokenUsage/updated":
		var p struct {
			TokenUsage struct {
				Last               struct{ InputTokens, OutputTokens int }
				ModelContextWindow int
			}
		}
		if json.Unmarshal(params, &p) == nil {
			u := p.TokenUsage
			usage := agent.ContextUsage{Used: u.Last.InputTokens + u.Last.OutputTokens, Size: u.ModelContextWindow}
			if usage != (agent.ContextUsage{}) {
				return []agent.Event{usage}
			}
		}
	case "thread/settings/updated":
		var p struct {
			Settings struct {
				Model         string            `json:"model"`
				Effort        string            `json:"effort"`
				Policy        string            `json:"approvalPolicy"`
				Reviewer      string            `json:"approvalsReviewer"`
				Collaboration collaborationMode `json:"collaborationMode"`
				Sandbox       struct {
					Type string `json:"type"`
				} `json:"sandboxPolicy"`
			} `json:"threadSettings"`
		}
		if json.Unmarshal(params, &p) == nil {
			cm := p.Settings.Collaboration
			effort := p.Settings.Effort
			if cm.Settings.Effort != nil {
				effort = *cm.Settings.Effort
			}
			out := []agent.Event{agent.SettingsReported{Model: firstNonEmpty(cm.Settings.Model, p.Settings.Model), Effort: effort}}
			if m := modeOf(p.Settings.Policy, p.Settings.Reviewer, p.Settings.Sandbox.Type); m != "" {
				out = append(out, agent.ModeReported{ID: m})
			}
			if cm.Mode != "" {
				out = append(out, agent.CollaborationModeReported{ID: cm.Mode})
			}
			return out
		}
	case "item/agentMessage/delta":
		if n.Delta == "" {
			return nil
		}
		out := t.attach(n.ItemID)
		t.replies[n.ItemID] = true
		return append(out, agent.ReplyDelta{ReplyID: n.ItemID, Text: n.Delta})
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		t.reasoning.WriteString(n.Delta)
		t.reasoningID = n.ItemID
	case "item/started":
		if n.Item.Type == "commandExecution" && n.TurnID != "" && n.Item.ID != "" {
			t.commands[n.Item.ID] = n.TurnID
		}
		if n.Item.Type == "fileChange" {
			t.files[n.Item.ID] = n.Item
		}
		if name, input, ok := tool(n.Item); ok {
			b, _ := json.Marshal(input)
			return []agent.Event{agent.ToolStarted{NativeThread: n.ThreadID, ChildThread: n.Item.AgentThreadID, ToolID: n.Item.ID, Name: name, Input: b,
				Changes: fileChanges(n.Item), Raw: params}}
		}
	case "item/completed":
		delete(t.commands, n.Item.ID)
		return t.completed(n.Item, n.ThreadID, params)
	case "item/commandExecution/outputDelta":
		if n.Delta != "" && n.TurnID != "" && t.commands[n.ItemID] == n.TurnID {
			return []agent.Event{agent.ToolOutputDelta{ToolID: n.ItemID, Text: n.Delta}}
		}
	case "turn/plan/updated":
		items := make([]agent.PlanItem, len(n.Plan))
		for i, s := range n.Plan {
			st := agent.PlanPending
			switch s.Status {
			case "inProgress":
				st = agent.PlanInProgress
			case "completed":
				st = agent.PlanCompleted
			}
			items[i] = agent.PlanItem{Text: s.Step, Status: st}
		}
		return []agent.Event{agent.PlanUpdated{PlanID: n.TurnID, Items: items, Raw: params}}
	case "error":
		if n.Error != nil && unauthorized.Match(n.Error.CodexErrorInfo) {
			// Signed out: no use waiting for its retries.
			if t.loggedOut {
				return nil
			}
			t.loggedOut = true
			// The session shows how to sign in.
			return []agent.Event{agent.NotLoggedIn{}}
		}
		if n.Error != nil && !n.WillRetry {
			return []agent.Event{agent.Failed{Message: n.Error.Message}}
		}
		if n.Error != nil {
			// As "Reconnecting... 2/5", while the network is down.
			msg := n.Error.Message
			if d := strings.TrimSpace(n.Error.AdditionalDetails); d != "" {
				msg += " (" + d + ")"
			}
			return []agent.Event{agent.Retrying{Message: msg}}
		}
	case "turn/completed":
		clear(t.files)
		clear(t.commands)
		loggedOut := t.loggedOut
		t.compacting, t.loggedOut = false, false
		out := t.flushReasoning()
		end := agent.TurnEnded{Native: n.Turn.Status, Boundary: n.Turn.ID}
		switch n.Turn.Status {
		case "completed":
			end.Reason = agent.EndCompleted
		case "interrupted":
			end.Interrupted, end.Reason = true, agent.EndCanceled
			if loggedOut {
				// The adapter stopped it, there being no use in going on.
				end.Reason = agent.EndFailed
			}
		case "failed":
			msg := ""
			end.Reason = agent.EndFailed
			if e := n.Turn.Error; e != nil {
				msg = e.Message
				var info string
				// The limits of codexErrorInfo; most others are objects.
				if json.Unmarshal(e.CodexErrorInfo, &info) == nil && (info == "contextWindowExceeded" || info == "usageLimitExceeded") {
					end.Reason, end.Native = agent.EndLimited, info
				}
			}
			out = append(out, agent.Failed{Message: msg})
		}
		return append(out, end)
	}
	return nil
}

func (t *thread) completed(it item, nativeThread string, raw json.RawMessage) []agent.Event {
	switch it.Type {
	case "agentMessage":
		out := t.attach(it.ID)
		if it.Text == "" && !t.replies[it.ID] {
			return out
		}
		delete(t.replies, it.ID)
		return append(out, agent.ReplyDone{ReplyID: it.ID, Text: it.Text, Raw: raw})
	case "plan":
		// A proposed plan's text: a reply of its own.
		if it.Text == "" {
			return nil
		}
		return []agent.Event{agent.ReplyDone{ReplyID: it.ID, Text: it.Text, Raw: raw}}
	case "enteredReviewMode", "exitedReviewMode":
		// A review's start, with what it reviews, and its end, with the
		// findings an agentMessage then says as the reply.
		return nil
	case "userMessage":
		// What the user sent, or the prompt a review sends for them. Only
		// what was steered has an ID of aibo's (Steer).
		if it.ClientID != "" {
			return []agent.Event{agent.Delivered{TurnID: it.ClientID, By: agent.ByEcho}}
		}
		return nil
	case "contextCompaction":
		trigger := "auto"
		if t.compacting {
			trigger = "manual"
		}
		// Codex does not say how many tokens.
		return []agent.Event{agent.Compacted{Trigger: trigger}}
	case "reasoning":
		if t.reasoning.Len() == 0 {
			// Not streamed: its text is in the item.
			t.reasoning.WriteString(strings.Join(append(it.Summary, it.Content...), "\n\n"))
			t.reasoningID = it.ID
		}
		return nil
	}
	if _, _, ok := tool(it); ok {
		out, failed := result(it)
		e := agent.ToolFinished{ToolID: it.ID, Output: out, IsError: failed, Raw: raw}
		e.Changes = fileChanges(it)
		if it.Type == "commandExecution" {
			e.ExitCode, e.Declined = it.ExitCode, it.Status == "declined"
			e.NativeThread = nativeThread
			e.KeepStreamedOutput = it.AggregatedOutput == nil && out == ""
		}
		return []agent.Event{e}
	}
	return nil
}

// attach gives the reasoning so far to the reply replyID.
func (t *thread) attach(replyID string) []agent.Event {
	if t.reasoning.Len() == 0 {
		return nil
	}
	text := t.reasoning.String()
	t.reasoning.Reset()
	return []agent.Event{agent.ThinkingDelta{ReplyID: replyID, Text: text}}
}

// flushReasoning makes reasoning no reply followed a reply of its own.
func (t *thread) flushReasoning() []agent.Event {
	if t.reasoning.Len() == 0 {
		return nil
	}
	id := t.reasoningID
	out := t.attach(id)
	return append(out, agent.ReplyDone{ReplyID: id})
}
