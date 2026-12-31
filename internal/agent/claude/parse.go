package claude

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// parser turns Claude Code's stream-json output, line by line, into the
// workbench's events.
//
// The session's own messages stream: stream_event deltas, then an
// assistant event per content block with the block whole. Text and
// thinking between tool calls make one reply, keyed by the API message's
// ID and how many tool calls came before in it. A subagent's messages
// (parent_tool_use_id) come only whole.
type parser struct {
	// log is the diagnostic log, for the messages it does not know;
	// unknownSeen are those logged, once each.
	log         *slog.Logger
	unknownSeen map[string]bool
	msg         string // the API message streaming
	seg         int    // tool calls so far in msg
	// started are the tool calls whose blocks started streaming, which
	// counted in seg already.
	started map[string]bool
	// thought is the reasoning streamed per reply.
	thought map[string]string
	// plans are the tool calls that were plans (TodoWrite), whose results
	// are not shown.
	plans map[string]bool
	// child counts a subagent's messages, to key them.
	child int
	// model is the main conversation's model, used to select its window
	// from the result's per-model usage.
	model string
	// interrupting is set when the turn was asked to stop.
	interrupting bool
	// loggedOut is set when the turn found Claude Code signed out.
	loggedOut bool
	// asks are the can_use_tool requests waiting for an answer, by their
	// request IDs.
	asks map[string]canUseTool
	// held is the end of the reply streaming, until its block stops: an
	// interruption comes between its whole text and its stop, and leaves
	// it unfinished.
	held []agent.Event
	// printed are the messages of local commands' output already told:
	// "/compact" tells the earlier ones again.
	printed map[string]bool
	// waiting are the user messages not repeated yet, in order; ended is set
	// from a turn's result until one of them, steered, begins the next turn;
	// cancels are the messages asked to be taken back, by request ID.
	waiting []written
	ended   bool
	cancels map[string]string
	// answers are the control requests whose answers are waited for (query),
	// by request ID; checkpoints is set when Claude Code keeps the files as
	// they are at each message (rewind.go).
	answers     map[string]chan<- json.RawMessage
	checkpoints bool
	// boundary is the UUID of the main conversation's last message in the
	// turn, while that is the model's: where a fork after the turn ends.
	boundary string
	goalTrack
}

// interruptedNote is the user message Claude Code adds when a turn is
// interrupted.
const interruptedNote = "[Request interrupted by user]"

func newParser() *parser {
	return &parser{log: agent.Discard, started: map[string]bool{}, thought: map[string]string{}, plans: map[string]bool{}, asks: map[string]canUseTool{},
		printed: map[string]bool{}, cancels: map[string]string{}, answers: map[string]chan<- json.RawMessage{}}
}

type envelope struct {
	Type string `json:"type"`
	// system/commands_changed: all the commands
	Commands []command `json:"commands"`
	// assistant: set on what a local command printed, as "/context", or
	// said it could not run ("/help" isn't available in this
	// environment)
	LocalRun        json.RawMessage `json:"local_command_run"`
	LocalOutcome    json.RawMessage `json:"local_command_outcome"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	ParentToolUseID string          `json:"parent_tool_use_id"`
	Event           json.RawMessage `json:"event"`
	Message         json.RawMessage `json:"message"`
	// result
	IsError        bool     `json:"is_error"`
	Result         string   `json:"result"`
	Errors         []string `json:"errors"`
	TerminalReason string   `json:"terminal_reason"`
	StopReason     string   `json:"stop_reason"`
	ModelUsage     map[string]struct {
		ContextWindow int `json:"contextWindow"`
	} `json:"modelUsage"`
	// system/compact_boundary
	CompactMetadata struct {
		Trigger    string `json:"trigger"`
		PreTokens  int    `json:"pre_tokens"`
		PostTokens int    `json:"post_tokens"`
	} `json:"compact_metadata"`
	// assistant: "authentication_failed" on the message Claude Code makes
	// up when signed out; system/api_retry: what went wrong
	Error string `json:"error"`
	// system/api_retry
	Attempt     int  `json:"attempt"`
	MaxRetries  int  `json:"max_retries"`
	ErrorStatus *int `json:"error_status"`
	// control_request
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	// control_response
	Response json.RawMessage `json:"response"`
	// system/init
	Mode  string `json:"permissionMode"`
	Model string `json:"model"`
	// user: the result of its tool_result, as Claude Code keeps it: for a
	// file changed, its patch (changes)
	ToolUseResult json.RawMessage `json:"tool_use_result"`
	// user: set on what aibo wrote, repeated under the UUID it gave
	IsReplay bool   `json:"isReplay"`
	UUID     string `json:"uuid"`
}

type streamEvent struct {
	Type    string `json:"type"`
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	ContentBlock block `json:"content_block"`
	Delta        struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type message struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
	Model   string          `json:"model"`
	Usage   struct {
		Input         int `json:"input_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

func (p *parser) reply() string { return fmt.Sprintf("%s#%d", p.msg, p.seg) }

// line parses one line of output.
func (p *parser) line(raw []byte) []agent.Event {
	var e envelope
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil // not an event: Claude Code's own noise
	}
	ours := e.IsReplay && slices.ContainsFunc(p.waiting, func(m written) bool { return m.uuid == e.UUID })
	if e.Type == "user" && !ours && p.held != nil && strings.Contains(string(e.Message), interruptedNote) {
		p.held = nil // the reply was cut short
	}
	var out []agent.Event
	if e.Type != "stream_event" || e.ParentToolUseID != "" {
		out, p.held = p.held, nil
	}
	return append(out, p.event(e, raw)...)
}

func (p *parser) event(e envelope, raw []byte) []agent.Event {
	switch e.Type {
	case "system":
		if e.Subtype == "init" && e.SessionID != "" {
			if e.Model != "" {
				p.model = e.Model
			}
			out := []agent.Event{agent.NativeSessionStarted{ID: e.SessionID}}
			// The mode as the turn starts: the Agent may have changed it,
			// leaving plan mode once its plan was approved.
			if e.Mode != "" {
				out = append(out, agent.ModeReported{ID: e.Mode})
			}
			return out
		}
		if e.Subtype == "api_retry" {
			msg := e.Error
			if e.ErrorStatus != nil && e.Error != "" {
				msg = fmt.Sprintf("%d %s", *e.ErrorStatus, e.Error)
			}
			return []agent.Event{agent.Retrying{Attempt: e.Attempt, Max: e.MaxRetries, Message: msg}}
		}
		if e.Subtype == "compact_boundary" {
			m := e.CompactMetadata
			return []agent.Event{agent.Compacted{Trigger: m.Trigger, PreTokens: m.PreTokens, PostTokens: m.PostTokens}}
		}
		if e.Subtype == "commands_changed" {
			return []agent.Event{agent.CommandsChanged{Commands: offered(e.Commands)}}
		}
		switch e.Subtype {
		case "status":
			// What it is busy with (compacting).
		case "session_title_changed":
			// Its own title, after "/rename" (aibo's controls carry that
			// out) or "/clear": aibo keeps its own.
		case "background_tasks_changed":
			// Its background tasks, which aibo does not show.
		case "thinking_tokens":
			// About how many tokens its reasoning took so far
			// (testdata/edit.jsonl), which aibo does not show.
		case goalEvent:
			return p.goalNews(raw)
		default:
			p.unknown(e, raw)
		}
	case "conversation_reset":
		// "/clear": the system/init of the turn that follows names the
		// new native session (its new_conversation_id does not).
		p.model = ""
		return []agent.Event{agent.ContextReset{}}
	case goalEvent:
		return p.goalNews(raw)
	case "rate_limit_event":
		// Its plan's limits; a limit hit fails the turn, which says so.
	case "stream_event":
		if e.ParentToolUseID == "" {
			return p.stream(e.Event)
		}
	case "assistant":
		return p.assistant(e, raw)
	case "user":
		if e.IsReplay && e.UUID != "" {
			if evs := p.echo(e.UUID); evs != nil {
				return evs
			}
		}
		return p.user(e, raw)
	case "result":
		return append(p.result(e), p.resultOver()...)
	case "control_response":
		// get_settings' answers say what the session uses, and
		// cancel_async_message's whether the message was taken back; a query
		// waits for its own. The others (initialize, set_model, interrupt…)
		// only acknowledge.
		var r struct {
			RequestID string `json:"request_id"`
			Response  struct {
				Applied *struct {
					Model  string `json:"model"`
					Effort string `json:"effort"`
				} `json:"applied"`
			} `json:"response"`
		}
		if json.Unmarshal(e.Response, &r) != nil || p.answered(r.RequestID, e.Response) {
			return nil
		}
		if strings.HasPrefix(r.RequestID, settingsReq) && r.Response.Applied != nil {
			return []agent.Event{agent.SettingsReported{Model: r.Response.Applied.Model, Effort: r.Response.Applied.Effort}}
		}
		return p.canceled(r.RequestID, e.Response)
	case "control_request":
		var r struct {
			Subtype string `json:"subtype"`
			canUseTool
		}
		if json.Unmarshal(e.Request, &r) == nil && r.Subtype == "can_use_tool" {
			p.asks[e.RequestID] = r.canUseTool
			return []agent.Event{approval(e.RequestID, r.canUseTool)}
		}
		p.unknown(envelope{Type: e.Type, Subtype: r.Subtype}, e.Request)
	default:
		p.unknown(e, raw)
	}
	return nil
}

// unknown writes a message it does not know to the diagnostic log: its
// type, subtype and fields' names, nothing they hold.
func (p *parser) unknown(e envelope, raw []byte) {
	if p.unknownSeen == nil {
		p.unknownSeen = map[string]bool{}
	}
	k := e.Type + "/" + e.Subtype
	if p.unknownSeen[k] {
		return
	}
	p.unknownSeen[k] = true
	p.log.Warn("unknown message", "type", e.Type, "subtype", e.Subtype, "fields", agent.Shape(raw))
}

func (p *parser) stream(raw json.RawMessage) []agent.Event {
	var se streamEvent
	if json.Unmarshal(raw, &se) != nil {
		return nil
	}
	switch se.Type {
	case "message_start":
		p.msg, p.seg = se.Message.ID, 0
	case "content_block_stop":
		out := p.held
		p.held = nil
		return out
	case "content_block_start":
		if se.ContentBlock.Type == "tool_use" {
			p.seg++
			p.started[se.ContentBlock.ID] = true
		}
	case "content_block_delta":
		switch se.Delta.Type {
		case "text_delta":
			if se.Delta.Text != "" {
				return []agent.Event{agent.ReplyDelta{ReplyID: p.reply(), Text: se.Delta.Text}}
			}
		case "thinking_delta":
			if se.Delta.Thinking != "" {
				p.thought[p.reply()] += se.Delta.Thinking
				return []agent.Event{agent.ThinkingDelta{ReplyID: p.reply(), Text: se.Delta.Thinking}}
			}
		}
	}
	return nil
}

func blocks(content json.RawMessage) []block {
	var bs []block
	if json.Unmarshal(content, &bs) == nil {
		return bs
	}
	var text string
	if json.Unmarshal(content, &text) == nil && text != "" {
		return []block{{Type: "text", Text: text}}
	}
	return nil
}

func (p *parser) assistant(e envelope, raw []byte) []agent.Event {
	if e.Error == "authentication_failed" {
		// Not a reply: Claude Code's "Not logged in · Please run /login".
		p.loggedOut = true
		return []agent.Event{agent.NotLoggedIn{}}
	}
	var m message
	if json.Unmarshal(e.Message, &m) != nil {
		return nil
	}
	parent := e.ParentToolUseID
	local := len(e.LocalRun) > 0 || len(e.LocalOutcome) > 0
	if local {
		if p.printed[m.ID] {
			return nil // told again, as "/compact" does
		}
		p.printed[m.ID] = true
	}
	var out []agent.Event
	if parent == "" {
		if m.Model != "" && m.Model != "<synthetic>" {
			p.model = m.Model
		}
		p.boundary = e.UUID
		if local || m.Model == "<synthetic>" {
			p.boundary = "" // Claude Code's own words, not the model's
		} else {
			p.worked = true
		}
		if used := m.Usage.Input + m.Usage.CacheCreation + m.Usage.CacheRead; used > 0 {
			out = append(out, agent.ContextUsage{Used: used})
		}
	}
	if parent == "" && m.ID != p.msg {
		// Not streamed (or the stream lost its start): key by this message.
		p.msg, p.seg = m.ID, 0
	}
	for _, b := range blocks(m.Content) {
		switch b.Type {
		case "text":
			if parent != "" {
				p.child++
				out = append(out, agent.ReplyDone{ReplyID: fmt.Sprintf("%s#%d", m.ID, p.child), Parent: parent, Text: b.Text})
				continue
			}
			if b.Text != "" {
				p.held = append(p.held, agent.ReplyDone{ReplyID: p.reply(), Text: b.Text, Raw: raw, CommandOutput: local})
			}
		case "thinking":
			if b.Thinking == "" {
				continue
			}
			if parent != "" {
				p.child++
				out = append(out, agent.ThinkingDelta{ReplyID: fmt.Sprintf("%s#%d", m.ID, p.child), Parent: parent, Text: b.Thinking})
				continue
			}
			if rest, ok := strings.CutPrefix(b.Thinking, p.thought[p.reply()]); ok && rest != "" {
				p.thought[p.reply()] = b.Thinking
				out = append(out, agent.ThinkingDelta{ReplyID: p.reply(), Text: rest})
			}
		case "tool_use":
			if parent == "" && !p.started[b.ID] {
				p.seg++
			}
			if parent == "" && b.Name == "TodoWrite" {
				if items, ok := todos(b.Input); ok {
					p.plans[b.ID] = true
					out = append(out, agent.PlanUpdated{PlanID: "todos", Items: items, Raw: raw})
					continue
				}
			}
			out = append(out, agent.ToolStarted{ToolID: b.ID, Parent: parent, Name: b.Name, Input: b.Input, Raw: raw})
		}
	}
	return out
}

// todos reads TodoWrite's input as a plan.
func todos(input json.RawMessage) ([]agent.PlanItem, bool) {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(input, &in) != nil || in.Todos == nil {
		return nil, false
	}
	items := make([]agent.PlanItem, len(in.Todos))
	for i, t := range in.Todos {
		st := agent.PlanPending
		switch t.Status {
		case "in_progress":
			st = agent.PlanInProgress
		case "completed":
			st = agent.PlanCompleted
		}
		items[i] = agent.PlanItem{Text: t.Content, Status: st}
	}
	return items, true
}

func (p *parser) user(e envelope, raw []byte) []agent.Event {
	var m message
	if json.Unmarshal(e.Message, &m) != nil {
		return nil
	}
	var out []agent.Event
	var results []block
	for _, b := range blocks(m.Content) {
		if b.Type == "tool_result" && e.ParentToolUseID == "" {
			p.boundary = "" // the turn goes on: the model answers it
		}
		if b.Type == "tool_result" && !p.plans[b.ToolUseID] {
			results = append(results, b)
		}
	}
	for _, b := range results {
		f := agent.ToolFinished{ToolID: b.ToolUseID, Parent: e.ParentToolUseID, Output: resultText(b.Content), IsError: b.IsError, Raw: raw}
		// The message's tool_use_result is of its one result.
		if len(results) == 1 && !b.IsError {
			f.Changes = changes(e.ToolUseResult)
		}
		out = append(out, f)
	}
	return out
}

// resultText is a tool result's content as text: a string, or blocks of
// text and images.
func resultText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []string
	for _, b := range blocks(content) {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

func (p *parser) result(e envelope) []agent.Event {
	// aborted_streaming: interrupted; aborted_tools: denied and stopped.
	interrupted := p.interrupting || strings.HasPrefix(e.TerminalReason, "aborted")
	var out []agent.Event
	if p.loggedOut {
		p.loggedOut, p.boundary = false, ""
		// NotLoggedIn said so: the session shows how to sign in.
		return []agent.Event{agent.TurnEnded{Reason: agent.EndFailed, Native: nativeEnd(e)}}
	}
	if size := e.ModelUsage[p.model].ContextWindow; size > 0 {
		out = append(out, agent.ContextUsage{Size: size})
	}
	if e.IsError && !interrupted {
		msg := e.Result
		if msg == "" {
			msg = strings.Join(e.Errors, "\n")
		}
		if msg == "" {
			msg = e.Subtype
		}
		out = append(out, agent.Failed{Message: msg})
	}
	end := agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: nativeEnd(e), Boundary: p.boundary}
	if !interrupted {
		end.Interrupted = false
		end.Reason, end.Native = endReason(e)
	}
	out = append(out, end)
	p.interrupting, p.boundary = false, ""
	p.child = 0
	clear(p.started)
	clear(p.thought)
	clear(p.asks)
	return out
}

// nativeEnd is Claude Code's word for how a turn ended.
func nativeEnd(e envelope) string {
	if e.TerminalReason != "" {
		return e.TerminalReason
	}
	return e.Subtype
}

// endReason reads a result that was not interrupted: why the turn ended,
// and the word that says so. The model's own stop_reason tells an answer
// cut short or refused, which the result can still call a success.
func endReason(e envelope) (agent.EndReason, string) {
	native := nativeEnd(e)
	switch {
	case e.TerminalReason == "max_turns", e.Subtype == "error_max_turns", e.Subtype == "error_max_budget_usd":
		return agent.EndLimited, native
	case e.StopReason == "max_tokens":
		return agent.EndLimited, e.StopReason
	case e.StopReason == "refusal":
		return agent.EndRefused, e.StopReason
	case e.IsError:
		return agent.EndFailed, native
	case native == "completed", native == "success":
		return agent.EndCompleted, native
	}
	return agent.EndUnknown, native
}
