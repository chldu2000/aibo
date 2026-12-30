package acp

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// Tool calls and terminals of ACP v2. Both are upserts by ID: a field left
// out stays, null clears it, and a value replaces it; chunks add. A call can
// go on after the work that began it, as in the background.

// call is a tool call as told so far.
type call struct {
	name, title, kind, status string
	content                   []callContent
	paths                     []string
	input, output             json.RawMessage
	done                      bool
}

// callContent is one item a call produced.
type callContent struct {
	Type       string
	Content    block  // content
	TerminalID string // terminal
	Changes    []diffChange
	Patch      *struct{ Format, Text string }
}

func (c callContent) isText() bool { return c.Type == "content" && c.Content.Type == "text" }

func (c *call) label() string {
	if c.title != "" {
		return c.title
	}
	return c.name
}

// field reads one field of a patch into v, which null clears. It returns
// false, v as it was, when the field is left out or not of v's type.
func field[T any](patch map[string]json.RawMessage, name string, v *T) bool {
	raw, ok := patch[name]
	if !ok {
		return false
	}
	var next T
	if present(raw) && json.Unmarshal(raw, &next) != nil {
		return false
	}
	*v = next
	return true
}

// callOf is the call of an update, new when it is the first of it, nil when
// the update is of none, or comes after the call's end.
func (s *session) callOf(id string, raw json.RawMessage) (c *call, known bool) {
	if id == "" {
		s.log.Debug("ACP tool call not understood", "shape", agent.Shape(raw))
		return nil, false
	}
	c, known = s.v2.calls[id]
	if !known {
		c = &call{}
		s.v2.calls[id] = c
	}
	if c.done {
		s.log.Debug("ACP tool call changed after its end")
		return nil, true
	}
	return c, known
}

func (s *session) callUpdated(raw json.RawMessage) {
	var patch map[string]json.RawMessage
	var id string
	json.Unmarshal(raw, &patch)
	field(patch, "toolCallId", &id)
	c, known := s.callOf(id, raw)
	if c == nil {
		return
	}
	before := c.label()
	field(patch, "name", &c.name)
	field(patch, "title", &c.title)
	field(patch, "kind", &c.kind)
	field(patch, "status", &c.status)
	newInput := field(patch, "rawInput", &c.input) && present(c.input)
	newOutput := field(patch, "rawOutput", &c.output)
	newOutput = field(patch, "content", &c.content) || newOutput
	var locations []struct{ Path string }
	if field(patch, "locations", &locations) {
		c.paths = nil
		for _, l := range locations {
			c.paths = append(c.paths, l.Path)
		}
	}
	u := agent.ToolUpdated{ToolID: id}
	if !known {
		s.callStarted(id, c, raw)
	} else {
		if c.label() != before {
			u.Name = c.label()
		}
		if newInput {
			u.Input = c.input
		}
	}
	// A status not known is work that goes on, as pending and paused are.
	final := c.status == "completed" || c.status == "failed" || c.status == "cancelled"
	if newOutput && !final {
		out := s.output(c)
		u.Output = &out
	}
	if u.Name != "" || u.Input != nil || u.Output != nil {
		s.tell(u)
	}
	if !final {
		return
	}
	s.mu.Lock()
	declined := s.declined[id]
	s.mu.Unlock()
	s.tell(agent.ToolFinished{NativeThread: s.id, ToolID: id, Output: s.output(c), ExitCode: s.exitCode(c),
		IsError: c.status != "completed", Declined: declined, Changes: s.changes(c), Raw: raw})
	*c = call{done: true} // the ID stays, for what is told of it still
}

// callStarted tells a new call, with the session's ID, by which the workbench
// knows it again when it ends after its turn.
func (s *session) callStarted(id string, c *call, raw json.RawMessage) {
	ev := agent.ToolStarted{NativeThread: s.id, ToolID: id, Name: c.label(), Changes: s.changes(c), Raw: raw}
	if present(c.input) {
		ev.Input = c.input
	}
	s.tell(ev)
}

func (s *session) callChunk(raw json.RawMessage) {
	var u struct {
		ToolCallID string
		Content    callContent
	}
	json.Unmarshal(raw, &u)
	c, known := s.callOf(u.ToolCallID, raw)
	if c == nil {
		return
	}
	if !known {
		s.callStarted(u.ToolCallID, c, raw)
	}
	if n := len(c.content); n > 0 && u.Content.isText() && c.content[n-1].isText() {
		// Text that goes on, as it is streamed.
		c.content[n-1].Content.Text += u.Content.Content.Text
		s.tell(agent.ToolOutputDelta{ToolID: u.ToolCallID, Text: u.Content.Content.Text})
		return
	}
	c.content = append(c.content, u.Content)
	s.showOutput(u.ToolCallID, c)
}

// showOutput tells a call's whole output.
func (s *session) showOutput(id string, c *call) {
	out := s.output(c)
	s.tell(agent.ToolUpdated{ToolID: id, Output: &out})
}

// output is the text a call shows: its content's, or else its raw output.
func (s *session) output(c *call) string {
	var parts []string
	goesOn := false // the item before was text, which this one continues
	for _, item := range c.content {
		text := ""
		switch {
		case item.isText():
			text = item.Content.Text
		case item.Type == "terminal":
			if t := s.v2.terminals[item.TerminalID]; t != nil {
				text = t.told()
			}
		case item.Type == "diff", item.Type == "session":
			// A diff shows as changes, and another session is not shown.
		default:
			s.log.Debug("unsupported ACP tool content", "type", item.Type, "content", item.Content.Type)
		}
		if item.isText() && goesOn {
			parts[len(parts)-1] += text
			continue
		}
		goesOn = item.isText()
		if text != "" || goesOn {
			parts = append(parts, text)
		}
	}
	if len(c.content) > 0 || !present(c.output) {
		return strings.Join(parts, "\n")
	}
	var text string
	if json.Unmarshal(c.output, &text) == nil {
		return text
	}
	var known struct{ Output string }
	if json.Unmarshal(c.output, &known) == nil && known.Output != "" {
		return known.Output
	}
	return string(c.output)
}

// exitCode is that of the one terminal a call ran.
func (s *session) exitCode(c *call) *int {
	var code *int
	n := 0
	for _, item := range c.content {
		if t := s.v2.terminals[item.TerminalID]; item.Type == "terminal" && t != nil {
			n++
			code = t.code
		}
	}
	if n != 1 {
		return nil
	}
	return code
}

func (s *session) changes(c *call) []agent.FileChange {
	var out []agent.FileChange
	for _, item := range c.content {
		if item.Type != "diff" {
			continue
		}
		patch := ""
		if item.Patch != nil && item.Patch.Format == "git_patch" {
			patch = item.Patch.Text
		}
		out = append(out, diffChanges(item.Changes, patch)...)
	}
	return out
}

func (s *session) terminalOf(id string) *terminal {
	t := s.v2.terminals[id]
	if t == nil {
		t = &terminal{}
		s.v2.terminals[id] = t
	}
	return t
}

func (s *session) terminalUpdated(raw json.RawMessage) {
	var patch map[string]json.RawMessage
	var id string
	json.Unmarshal(raw, &patch)
	if field(patch, "terminalId", &id); id == "" {
		s.log.Debug("ACP terminal not understood", "shape", agent.Shape(raw))
		return
	}
	t := s.terminalOf(id)
	var exit *struct{ ExitCode *int }
	if field(patch, "exitStatus", &exit) {
		t.exited, t.code = exit != nil, nil
		if exit != nil {
			t.code = exit.ExitCode
		}
	}
	var output *struct{ Data string }
	if !field(patch, "output", &output) {
		return
	}
	next := &terminal{exited: t.exited, code: t.code}
	s.v2.terminals[id] = next
	if output != nil {
		s.fill(next, output.Data)
	}
	for id, c := range s.callsOf(id) {
		s.showOutput(id, c)
	}
}

func (s *session) terminalChunk(raw json.RawMessage) {
	var u struct{ TerminalID, Data string }
	if json.Unmarshal(raw, &u) != nil || u.TerminalID == "" {
		s.log.Debug("ACP terminal not understood", "shape", agent.Shape(raw))
		return
	}
	more := s.fill(s.terminalOf(u.TerminalID), u.Data)
	if more == "" {
		return
	}
	for id, c := range s.callsOf(u.TerminalID) {
		if len(c.content) == 1 {
			s.tell(agent.ToolOutputDelta{ToolID: id, Text: more})
		} else {
			s.showOutput(id, c)
		}
	}
}

// fill adds base64 data to a terminal, and returns the text it shows more.
func (s *session) fill(t *terminal, data string) string {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		s.log.Warn("ACP terminal output is not base64")
		return ""
	}
	return t.write(b)
}

// callsOf are the calls not ended that show a terminal.
func (s *session) callsOf(terminal string) map[string]*call {
	out := map[string]*call{}
	for id, c := range s.v2.calls {
		for _, item := range c.content {
			if item.Type == "terminal" && item.TerminalID == terminal {
				out[id] = c
			}
		}
	}
	return out
}

// forgetTerminals drops, as work ends, the terminals no call shows any more.
func (s *session) forgetTerminals() {
	for id, t := range s.v2.terminals {
		if t.exited && len(s.callsOf(id)) == 0 {
			delete(s.v2.terminals, id)
		}
	}
}
