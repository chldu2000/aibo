package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// countedID is an ID Codex counts as it reads a record without IDs of its
// own ("item-1"): it names nothing beyond one reading, nor for sure in it.
var countedID = regexp.MustCompile(`^item[-_]?\d+$`)

// historyReader turns the items of a thread's turns into the workbench's. As
// for a running thread (parse.go), reasoning goes with the reply that follows
// it in the turn.
//
// How a turn ended, and with which error, is not part of a HistoryItem: what
// the turn got to is.
type historyReader struct {
	log *slog.Logger
	// stable: the thread keeps the IDs of its messages (historyMode).
	stable   bool
	messages int // the user's and the Agent's so far
	items    []agent.HistoryItem
	// open are the calls told without their result, by the native ID; tools
	// the ToolIDs given out.
	open    map[string]openCall
	tools   map[string]bool
	unknown map[string]bool // the types logged

	// Of the turn being read.
	turn      string
	reasoning []string
	reasoned  historyEntry // the reasoning's first item
	review    *agent.HistoryItem
}

type openCall struct {
	toolID, kind, name string
	input              []byte
}

// historyEntry is what every item has.
type historyEntry struct {
	Type, ID    string
	StartedAtMs int64
}

func newHistoryReader(log *slog.Logger, stable bool) *historyReader {
	return &historyReader{log: log, stable: stable, open: map[string]openCall{}, tools: map[string]bool{}, unknown: map[string]bool{}}
}

// take returns the items read since it was last called.
func (r *historyReader) take() []agent.HistoryItem {
	items := r.items
	r.items = nil
	return items
}

// identityDigest is a digest of what the native IDs made of the items: which
// result is which call's, and the IDs that are stable. A call counts by its
// place among the calls, so that other IDs with the same pairs, as those
// counted anew, change nothing.
type identityDigest struct {
	sum   hash.Hash
	calls map[string]int // by ToolID, from 1
}

func newIdentityDigest() *identityDigest {
	return &identityDigest{sum: sha256.New(), calls: map[string]int{}}
}

// add takes the items that follow; how they are split into batches does not
// count.
func (d *identityDigest) add(items []agent.HistoryItem) {
	for _, it := range items {
		id, call := "", 0
		if it.StableID {
			id = it.NativeID
		}
		switch {
		case it.Call != nil:
			call = len(d.calls) + 1
			d.calls[it.Call.ToolID] = call
		case it.Result != nil:
			call = d.calls[it.Result.ToolID]
		}
		fmt.Fprintf(d.sum, "%q %q %d\n", it.Kind, id, call)
	}
}

func (r *historyReader) readTurn(t historyTurn) {
	r.turn = t.ID
	for _, raw := range t.Items {
		r.readItem(raw)
	}
	if r.review != nil {
		// No reply repeated the review's findings.
		r.message(*r.review)
		r.review = nil
	}
	if len(r.reasoning) > 0 {
		r.message(r.item(agent.HistoryReply, r.reasoned))
	}
}

// item is an item of the entry e.
func (r *historyReader) item(kind agent.HistoryItemKind, e historyEntry) agent.HistoryItem {
	it := agent.HistoryItem{Kind: kind, NativeID: e.ID, TurnID: r.turn}
	if e.StartedAtMs > 0 {
		it.At = time.UnixMilli(e.StartedAtMs)
	}
	// Seen to be the same in later readings: messages, not yet tool calls.
	it.StableID = r.stable && (e.Type == "userMessage" || e.Type == "agentMessage") && e.ID != "" && !countedID.MatchString(e.ID)
	return it
}

func (r *historyReader) add(it agent.HistoryItem) { r.items = append(r.items, it) }

// message adds what the user or the Agent said; a reply takes the reasoning
// before it.
func (r *historyReader) message(it agent.HistoryItem) {
	if it.Kind == agent.HistoryReply {
		it.Thinking = strings.Join(r.reasoning, "\n\n")
		r.reasoning = nil
	}
	if it.Text == "" && it.Thinking == "" && len(it.Attachments) == 0 {
		return // nothing was said
	}
	r.messages++
	r.add(it)
}

func (r *historyReader) missing(e historyEntry, kind agent.HistoryGapKind, native string) {
	it := r.item(agent.HistoryMissing, e)
	it.Gap = &agent.HistoryGap{Kind: kind, Native: native}
	r.add(it)
}

// notUnderstood marks an entry the adapter cannot tell, and logs its type and
// its fields' names once.
func (r *historyReader) notUnderstood(e historyEntry, raw json.RawMessage) {
	r.missing(e, agent.HistoryGapUnknown, e.Type)
	if !r.unknown[e.Type] {
		r.unknown[e.Type] = true
		r.log.Warn("unknown item in a thread's history", "type", e.Type, "fields", agent.Shape(raw))
	}
}

func (r *historyReader) readItem(raw json.RawMessage) {
	var e historyEntry
	if json.Unmarshal(raw, &e) != nil {
		r.notUnderstood(e, raw)
		return
	}
	switch e.Type {
	case "userMessage":
		r.userMessage(e, raw)
		return
	case "functionCallOutput":
		r.functionOutput(e, raw)
		return
	case "imageView":
		r.imageView(e, raw)
		return
	case "imageGeneration":
		r.imageGeneration(e, raw)
		return
	case "sleep", "enteredReviewMode":
		// A pause holds nothing; the prompt after a review's start says what
		// is reviewed.
		return
	}
	var it item
	if json.Unmarshal(raw, &it) != nil {
		r.notUnderstood(e, raw)
		return
	}
	switch e.Type {
	case "agentMessage":
		out := r.item(agent.HistoryReply, e)
		out.Text = it.Text
		if it.Text != "" {
			r.review = nil // the reply says the findings
		}
		r.message(out)
		var asks struct{ Questions []json.RawMessage }
		if json.Unmarshal(raw, &asks) != nil || len(asks.Questions) > 0 {
			r.missing(e, agent.HistoryGapUnknown, "agentMessage/questions")
		}
	case "plan":
		// A proposed plan's text: a reply, as when it runs.
		out := r.item(agent.HistoryReply, e)
		out.Text = it.Text
		r.message(out)
	case "reasoning":
		if text := strings.Join(append(it.Summary, it.Content...), "\n\n"); text != "" {
			if len(r.reasoning) == 0 {
				r.reasoned = e
			}
			r.reasoning = append(r.reasoning, text)
		}
	case "exitedReviewMode":
		var review struct{ Review string }
		json.Unmarshal(raw, &review)
		out := r.item(agent.HistoryReply, e)
		out.Text = review.Review
		r.review = &out
	case "contextCompaction":
		// Codex keeps the turns before a compaction, and does not tell its
		// summary. With none before it, they are gone.
		if r.messages == 0 && len(r.tools) == 0 {
			r.missing(e, agent.HistoryGapCompacted, "")
		}
		r.add(r.item(agent.HistoryCompaction, e))
	case "subAgentActivity":
		if _, _, ok := tool(it); ok {
			r.toolCall(e, it)
		}
		// Its later kinds report on a subagent whose call is shown already.
	default:
		if _, _, ok := tool(it); !ok {
			// Among them hookPrompt: neither the user's words nor a reply.
			r.notUnderstood(e, raw)
			return
		}
		r.toolCall(e, it)
	}
}

func (r *historyReader) userMessage(e historyEntry, raw json.RawMessage) {
	var m struct {
		Content []struct{ Type, Text, URL, Path, Name string }
	}
	if json.Unmarshal(raw, &m) != nil || m.Content == nil {
		r.notUnderstood(e, raw)
		return
	}
	out := r.item(agent.HistoryUser, e)
	var texts, unknown []string
	for _, c := range m.Content {
		switch c.Type {
		case "text":
			texts = append(texts, c.Text)
		case "image", "audio":
			// The URL may hold the content itself, or a place to fetch it from:
			// only its type is kept.
			out.Attachments = append(out.Attachments, agent.HistoryAttachment{MIME: dataMIME(c.URL)})
		case "localImage", "localAudio":
			out.Attachments = append(out.Attachments, agent.HistoryAttachment{Name: baseName(c.Path), MIME: imageMIME(c.Path)})
		case "mention", "skill":
			out.Attachments = append(out.Attachments, agent.HistoryAttachment{Name: baseName(c.Name)})
		default:
			unknown = append(unknown, c.Type)
		}
	}
	out.Text = strings.Join(texts, "\n")
	r.message(out)
	for _, kind := range unknown {
		r.missing(e, agent.HistoryGapUnknown, "userMessage/"+kind)
	}
}

// toolCall adds a tool's call and, once it ended, its result: one item of
// Codex's. A call told first without its result, and again with it later, as
// for a command that outlived its turn, stays one call.
func (r *historyReader) toolCall(e historyEntry, it item) {
	name, input, _ := tool(it)
	in, err := json.Marshal(input)
	if err != nil {
		in = nil
	}
	ended := it.Status != "inProgress"
	call, told := r.open[e.ID]
	// The ID alone, above all one that was counted, does not make it the same.
	told = told && !countedID.MatchString(e.ID) && call.kind == it.Type && call.name == name && bytes.Equal(call.input, in)
	if !told {
		call = openCall{r.toolID(e.ID), it.Type, name, in}
		out := r.item(agent.HistoryToolCall, e)
		out.Call = &agent.HistoryCall{ToolID: call.toolID, Name: name, Input: in, Changes: fileChanges(it)}
		r.add(out)
	}
	if !ended {
		r.open[e.ID] = call
		return
	}
	delete(r.open, e.ID)
	text, failed := result(it)
	out := r.item(agent.HistoryToolResult, e)
	out.Result = &agent.HistoryOutcome{ToolID: call.toolID, Output: text, IsError: failed || it.Status == "interrupted", Declined: it.Status == "declined"}
	if it.Type == "commandExecution" {
		out.Result.ExitCode = it.ExitCode
	}
	if told {
		out.Result.Changes = fileChanges(it)
	}
	r.add(out)
	// What the output's text leaves out, as images.
	if it.Result != nil {
		for _, c := range it.Result.Content {
			if c.Type != "text" {
				r.missing(e, agent.HistoryGapUnavailable, it.Type+"/"+c.Type)
			}
		}
	}
	for _, c := range it.ContentItems {
		if c.Type != "inputText" {
			r.missing(e, agent.HistoryGapUnavailable, it.Type+"/"+c.Type)
		}
	}
}

// toolID is the ToolID of a new call: its native ID, unless another call
// has it already.
func (r *historyReader) toolID(native string) string {
	id := native
	if id == "" || r.tools[id] {
		id = r.turn + "/" + native
	}
	for n, base := 2, id; r.tools[id]; n++ {
		id = fmt.Sprintf("%s#%d", base, n)
	}
	r.tools[id] = true
	return id
}

// simpleCall adds a call and its result for an item that tool does not know.
func (r *historyReader) simpleCall(e historyEntry, name string, input any, output string) {
	call := r.item(agent.HistoryToolCall, e)
	call.Call = &agent.HistoryCall{ToolID: r.toolID(e.ID), Name: name}
	if input != nil {
		call.Call.Input, _ = json.Marshal(input)
	}
	r.add(call)
	r.outcome(e, call.Call.ToolID, output)
}

func (r *historyReader) outcome(e historyEntry, toolID, output string) {
	out := r.item(agent.HistoryToolResult, e)
	out.Result = &agent.HistoryOutcome{ToolID: toolID, Output: output}
	r.add(out)
}

// functionOutput adds the output of a function: that of an open call of its
// ID, or else of a call of its own.
func (r *historyReader) functionOutput(e historyEntry, raw json.RawMessage) {
	var f struct {
		Name, Namespace string
		Output          json.RawMessage
	}
	if json.Unmarshal(raw, &f) != nil {
		r.notUnderstood(e, raw)
		return
	}
	var text string
	var lost []string
	if json.Unmarshal(f.Output, &text) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(f.Output, &parts) != nil {
			r.notUnderstood(e, raw)
			return
		}
		var texts []string
		for _, p := range parts {
			if p.Type == "input_text" {
				texts = append(texts, p.Text)
			} else {
				lost = append(lost, p.Type)
			}
		}
		text = strings.Join(texts, "\n")
	}
	if call, ok := r.open[e.ID]; ok && !countedID.MatchString(e.ID) {
		delete(r.open, e.ID)
		r.outcome(e, call.toolID, text)
	} else {
		name := f.Name
		if f.Namespace != "" {
			name = f.Namespace + "." + name
		}
		r.simpleCall(e, name, nil, text)
	}
	for _, kind := range lost {
		r.missing(e, agent.HistoryGapUnavailable, e.Type+"/"+kind)
	}
}

// imageView is a look the Agent took at an image. Its path is shown, never
// opened.
func (r *historyReader) imageView(e historyEntry, raw json.RawMessage) {
	var v struct{ Path string }
	if json.Unmarshal(raw, &v) != nil {
		r.notUnderstood(e, raw)
		return
	}
	r.simpleCall(e, "view_image", map[string]any{"path": v.Path}, "")
}

// imageGeneration is an image the Agent made: a placeholder of it, as its
// content is not read.
func (r *historyReader) imageGeneration(e historyEntry, raw json.RawMessage) {
	var g struct {
		SavedPath string
		Failure   json.RawMessage
	}
	if json.Unmarshal(raw, &g) != nil {
		r.notUnderstood(e, raw)
		return
	}
	if g.SavedPath == "" || g.Failure != nil && string(g.Failure) != "null" {
		r.missing(e, agent.HistoryGapUnavailable, e.Type)
		return
	}
	out := r.item(agent.HistoryReply, e)
	out.Attachments = []agent.HistoryAttachment{{Name: baseName(g.SavedPath), MIME: imageMIME(g.SavedPath)}}
	r.message(out)
}

// baseName is the last part of a path of any system.
func baseName(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// imageMIME is an image's type by its name, "" for others.
func imageMIME(path string) string {
	name := strings.ToLower(baseName(path))
	switch name[strings.LastIndexByte(name, '.')+1:] {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	}
	return ""
}

// dataMIME is the type a data URL names, "" for any other URL.
func dataMIME(url string) string {
	rest, ok := strings.CutPrefix(url, "data:")
	end := strings.IndexAny(rest, ";,")
	if !ok || end < 0 {
		return ""
	}
	return rest[:end]
}
