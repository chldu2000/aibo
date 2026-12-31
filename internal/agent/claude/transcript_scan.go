package claude

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// transcriptLineMax is the longest line read. Tool results, images included,
// come in one.
const transcriptLineMax = 256 << 20

// transcriptLine is a line of a record. Not every type has every field, and
// only those with a UUID take part in the conversation's tree.
type transcriptLine struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	UUID       string `json:"uuid"`
	ParentUUID string `json:"parentUuid"`
	SessionID  string `json:"sessionId"`
	CWD        string `json:"cwd"`
	Timestamp  string `json:"timestamp"`
	Entrypoint string `json:"entrypoint"`
	// IsSidechain is a subagent's, IsMeta what Claude Code tells the model by
	// itself, IsCompactSummary the summary after a compaction.
	IsSidechain      bool `json:"isSidechain"`
	IsMeta           bool `json:"isMeta"`
	IsCompactSummary bool `json:"isCompactSummary"`
	// SourceTool is the message that made the call a tool result answers.
	SourceTool      string          `json:"sourceToolAssistantUUID"`
	Message         json.RawMessage `json:"message"`
	ToolUseResult   json.RawMessage `json:"toolUseResult"`
	CompactMetadata json.RawMessage `json:"compactMetadata"`
	Attachment      json.RawMessage `json:"attachment"`
	Content         json.RawMessage `json:"content"`
	// The user's title ("custom-title") and Claude Code's own ("ai-title").
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
}

func (l transcriptLine) isMessage() bool { return l.Type == "user" || l.Type == "assistant" }

func (l transcriptLine) at() time.Time {
	t, err := time.Parse(time.RFC3339, l.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return t
}

// session is the native session as its first message tells of it.
func (l transcriptLine) session(id string) agent.HistorySession {
	return agent.HistorySession{ID: id, Source: agent.HistorySource{Agent: Kind, Client: formatWord(l.Entrypoint)},
		Workspace: l.CWD, CreatedAt: l.at(), ActiveAt: l.at()}
}

// decodeLine decodes a line. In one that takes no part in the conversation, a
// field may well be of another type than the messages' of that name.
func decodeLine(raw []byte) (transcriptLine, error) {
	var l transcriptLine
	err := json.Unmarshal(raw, &l)
	var mistyped *json.UnmarshalTypeError
	if errors.As(err, &mistyped) && l.Type != "" && l.UUID == "" && !l.isMessage() {
		err = nil
	}
	return l, err
}

var formatWords = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// formatWord is s if it can be a word of the format, not something a user or a
// model wrote.
func formatWord(s string) string {
	if formatWords.MatchString(s) {
		return s
	}
	return ""
}

// transcriptTitles are the titles a record gives its session, the last of
// each kind.
type transcriptTitles struct{ custom, ai string }

func (t *transcriptTitles) note(l transcriptLine, id string) {
	if l.SessionID != "" && l.SessionID != id {
		return
	}
	switch l.Type {
	case "custom-title":
		t.custom = l.CustomTitle
	case "ai-title":
		t.ai = l.AITitle
	}
}

func (t transcriptTitles) title() string {
	if s := strings.TrimSpace(t.custom); s != "" {
		return s
	}
	return strings.TrimSpace(t.ai)
}

// eachLine hands f the lines of r, each with where it starts and whether it
// has its newline. raw is only valid during the call.
func eachLine(ctx context.Context, r io.Reader, f func(off int64, raw []byte, ended bool) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	for off := int64(0); ; off += int64(len(buf)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		buf = buf[:0]
		for {
			part, err := br.ReadSlice('\n')
			buf = append(buf, part...)
			if len(buf) > transcriptLineMax {
				return unreliable("a line is too long")
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 {
					return nil
				}
				return f(off, buf, false)
			}
			if err != nil {
				return interrupted(err)
			}
			break
		}
		if err := f(off, buf, true); err != nil {
			return err
		}
	}
}

func unreliable(why string) error {
	return fmt.Errorf("%w: %s", agent.ErrHistoryUnreliable, why)
}

// transcriptEntry is what is kept in memory of a line with a UUID: how it
// hangs together with others, and where to read the rest.
type transcriptEntry struct {
	kind, uuid, parent string
	source, messageID  string
	side, summary      bool
	// boundary is a compaction's; segment is what it kept of the messages
	// before, and strange that it kept some in a way not understood.
	boundary bool
	segment  *transcriptSegment
	strange  bool
	// calls and results are the tool_use IDs of its blocks.
	calls, results []string
	at             time.Time

	off  int64
	size int
	sum  [sha256.Size]byte
}

func (e *transcriptEntry) isMessage() bool { return e.kind == "user" || e.kind == "assistant" }

// transcriptSegment is the messages from Head to Tail that a compaction left
// as they were. They stand before its boundary, and belong after Anchor.
type transcriptSegment struct {
	Head   string `json:"headUuid"`
	Anchor string `json:"anchorUuid"`
	Tail   string `json:"tailUuid"`
}

// transcript is a record whose conversation is known.
type transcript struct {
	entries []transcriptEntry
	byID    map[string]int
	leaf    int // the last message, -1 for none
	order   []int
	session agent.HistorySession
	titles  transcriptTitles

	size int64
	mod  time.Time
}

// readTranscript reads which messages f, the record of the session id, is made
// of, and verifies whose it is.
func readTranscript(ctx context.Context, f *os.File, id string, places []string) (*transcript, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, interrupted(err)
	}
	if !st.Mode().IsRegular() {
		return nil, agent.ErrHistoryNotFound
	}
	t := &transcript{byID: map[string]int{}, leaf: -1, size: st.Size(), mod: st.ModTime()}
	err = eachLine(ctx, io.NewSectionReader(f, 0, t.size), func(off int64, raw []byte, ended bool) error {
		if !ended && !json.Valid(raw) {
			return fmt.Errorf("%w: its last line is not finished", agent.ErrHistoryChanging)
		}
		return t.add(off, raw, id)
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := t.unchanged(f); err != nil {
		return nil, err // which may be why it looked damaged
	}
	if err != nil {
		return nil, err
	}
	if t.leaf < 0 {
		return nil, agent.ErrHistoryEmpty
	}
	// Where the session started: later ones follow the Agent's cd.
	if !ranIn(t.session.Workspace, places) {
		return nil, agent.ErrHistoryWorkspace
	}
	t.session.Title = t.titles.title()
	t.order, err = t.conversation()
	return t, err
}

// unchanged fails when f was written to since it was opened.
func (t *transcript) unchanged(f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return interrupted(err)
	}
	if st.Size() != t.size || !st.ModTime().Equal(t.mod) {
		return agent.ErrHistoryChanging
	}
	return nil
}

// add takes in a line.
func (t *transcript) add(off int64, raw []byte, id string) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	l, err := decodeLine(raw)
	if err != nil {
		return unreliable("a line is damaged")
	}
	t.titles.note(l, id)
	if l.UUID == "" {
		if l.isMessage() {
			return unreliable("a message has no ID")
		}
		// The rest is about the session, not in it: its titles, snapshots of
		// files, and messages queued, which follow as the user's once sent.
		return nil
	}
	if l.SessionID != id && (l.isMessage() || l.SessionID != "") {
		return unreliable("a message is of another session")
	}
	e := transcriptEntry{kind: l.Type, uuid: l.UUID, parent: l.ParentUUID, source: l.SourceTool,
		side: l.IsSidechain, summary: l.IsCompactSummary, at: l.at(), off: off, size: len(raw), sum: sha256.Sum256(raw)}
	if old, ok := t.byID[e.uuid]; ok {
		if t.entries[old].sum != e.sum {
			return unreliable("two messages have one ID")
		}
		return nil // written twice
	}
	switch {
	case l.isMessage():
		var bs []transcriptBlock
		if e.messageID, bs, err = messageBlocks(l.Message); err != nil {
			return unreliable("a message is damaged")
		}
		for _, b := range bs {
			switch {
			case l.Type == "assistant" && b.Type == "tool_use":
				e.calls = append(e.calls, b.ID)
			case l.Type == "user" && b.Type == "tool_result":
				e.results = append(e.results, b.ToolUseID)
			}
		}
	case l.Type == "system" && l.Subtype == "compact_boundary":
		e.boundary = true
		e.segment, err = keptSegment(l.CompactMetadata)
		e.strange = err != nil
	}
	n := len(t.entries)
	t.byID[e.uuid] = n
	t.entries = append(t.entries, e)
	if l.isMessage() && !l.IsSidechain {
		if t.leaf < 0 {
			t.session = l.session(id)
		}
		if e.at.After(t.session.ActiveAt) {
			t.session.ActiveAt = e.at
		}
		t.leaf = n
	}
	return nil
}

// keptSegment reads which messages a compaction kept, nil for none. What it
// does not know for sure is an error: messages would go missing unsaid.
func keptSegment(metadata json.RawMessage) (*transcriptSegment, error) {
	if len(metadata) == 0 {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &fields); err != nil {
		return nil, err
	}
	var seg *transcriptSegment
	for k, v := range fields {
		if !strings.HasPrefix(strings.ToLower(k), "preserved") || string(v) == "null" {
			continue
		}
		if k != "preservedSegment" {
			return nil, errors.New("messages kept in an unknown way")
		}
		seg = &transcriptSegment{}
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.DisallowUnknownFields()
		if err := dec.Decode(seg); err != nil {
			return nil, err
		}
		if seg.Head == "" || seg.Anchor == "" || seg.Tail == "" {
			return nil, errors.New("a segment without its ends")
		}
	}
	return seg, nil
}

// transcriptBlock is a content block; Title and Source are of attachments.
type transcriptBlock struct {
	block
	Title  string `json:"title"`
	Source struct {
		MediaType string `json:"media_type"`
	} `json:"source"`
}

// messageBlocks are a message's API ID, which the lines of one reply share,
// and its content.
func messageBlocks(raw json.RawMessage) (id string, bs []transcriptBlock, err error) {
	var m struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", nil, err
	}
	var text string
	if json.Unmarshal(m.Content, &text) == nil { // also null
		if text != "" {
			bs = []transcriptBlock{{block: block{Type: "text", Text: text}}}
		}
		return m.ID, bs, nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(m.Content, &raws); err != nil {
		return "", nil, err
	}
	for _, r := range raws {
		var b transcriptBlock
		if err := json.Unmarshal(r, &b); err != nil || b.Type == "" {
			switch b.Type {
			case "", "text", "thinking", "tool_use", "tool_result", "image", "document":
				return "", nil, errors.New("a damaged block")
			}
			// Of a type not known, with a field another one uses otherwise.
		}
		if b.Type == "tool_use" && b.ID == "" || b.Type == "tool_result" && b.ToolUseID == "" {
			return "", nil, errors.New("a tool's block without its ID")
		}
		bs = append(bs, b)
	}
	return m.ID, bs, nil
}
