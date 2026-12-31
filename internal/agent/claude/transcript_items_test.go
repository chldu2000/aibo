package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// transcriptText is a record of the samples' session, each line given as
// "<uuid> <parent, or -> <type> <the rest of its fields>".
func transcriptText(lines ...string) []byte {
	var b strings.Builder
	for _, l := range lines {
		p := strings.SplitN(l, " ", 4)
		parent := `"` + p[1] + `"`
		if p[1] == "-" {
			parent = "null"
		}
		fmt.Fprintf(&b, `{"uuid":%q,"parentUuid":%s,"type":%q,"sessionId":%q,"cwd":%q,"timestamp":"2000-01-01T00:00:00Z",%s}`+"\n",
			p[0], parent, p[2], transcriptID, transcriptWorkspace, p[3])
	}
	return []byte(b.String())
}

const (
	askedLine   = `u1 - user "message":{"role":"user","content":"question"}`
	repliedLine = `u9 u1 assistant "message":{"id":"m9","content":[{"type":"text","text":"answer"}]}`
)

func TestTranscriptItems(t *testing.T) {
	items, _, err := readRecord(t, transcriptText(
		`u1 - user "message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},{"type":"document","title":"C:\\dir\\a.pdf","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}},{"type":"text","text":"question"}]}`,
		`u2 u1 assistant "message":{"id":"m1","content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"first"},{"type":"tool_use","id":"t1","name":"Edit","input":{"a":1}},{"type":"text","text":"then"}]}`,
		`u3 u2 user "sourceToolAssistantUUID":"u2","toolUseResult":{"filePath":"/w/a","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":1,"lines":["-a","+b"]}]},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"done"}]}]}`,
		`u4 u3 assistant "message":{"id":"m2","content":[{"type":"tool_use","id":"t2","name":"TodoWrite","input":{"todos":[{"content":"x","status":"completed"}]}}]}`,
		`u5 u4 user "message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}`,
		`u6 u5 assistant "message":{"id":"m3","content":[{"type":"tool_use","id":"t3","name":"Bash","input":{}}]}`,
		`u7 u6 user "message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t3","content":"no such file","is_error":true}]}`,
		`u8 u7 system "subtype":"local_command","content":"<local-command-stdout>printed</local-command-stdout>"`,
		`u9 u8 system "subtype":"turn_duration"`,
		`u10 u9 attachment "attachment":{"type":"queued_command","prompt":"secret"}`,
		`u11 u10 attachment "attachment":{"type":"goal_status"}`,
		`u12 u11 novelty "content":"secret"`,
		`u13 u12 assistant "message":{"id":"m4","content":[{"type":"novel_block","source":"secret"},{"type":"redacted_thinking","data":"x"},{"type":"text","text":"/clear @file"}]}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		if !it.StableID || it.At.IsZero() {
			t.Errorf("%+v is not identified or dated", it)
		}
		s := it.NativeID + " " + string(it.Kind)
		switch it.Kind {
		case agent.HistoryUser, agent.HistoryReply:
			s += fmt.Sprintf(" %s|%s|%v|%v", it.Text, it.Thinking, it.CommandOutput, it.Attachments)
		case agent.HistoryToolCall:
			s += " " + it.Call.ToolID + " " + it.Call.Name + " " + string(it.Call.Input)
		case agent.HistoryToolResult:
			s += fmt.Sprintf(" %s %s %v %d", it.Result.ToolID, it.Result.Output, it.Result.IsError, len(it.Result.Changes))
		case agent.HistoryPlan:
			s += fmt.Sprintf(" %v", it.Plan)
		case agent.HistoryMissing:
			s += " " + string(it.Gap.Kind) + " " + it.Gap.Native
		}
		got = append(got, s)
	}
	want := []string{
		"u1 user question||false|[{ image/png} {a.pdf application/pdf}]",
		"u2 reply first|hm|false|[]",
		`u2 tool_call t1 Edit {"a":1}`,
		"u2 reply then||false|[]",
		"u3 tool_result t1 done false 1",
		fmt.Sprintf("u4 plan %v", []agent.PlanItem{{Text: "x", Status: agent.PlanCompleted}}),
		"u6 tool_call t3 Bash {}",
		"u7 tool_result t3 no such file true 0",
		"u8 reply printed||true|[]",
		"u10 missing unknown attachment/queued_command",
		"u12 missing unknown novelty",
		"u13 missing unknown assistant/novel_block",
		"u13 reply /clear @file||false|[]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Of a message whose lines and results lie on several branches of one group,
// all come back, the results in the order of their calls.
func TestTranscriptParallelCalls(t *testing.T) {
	call := func(id string) string {
		return `"message":{"id":"m1","content":[{"type":"tool_use","id":"` + id + `","name":"Read","input":{}}]}`
	}
	result := func(id string) string {
		return `"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"r"}]}`
	}
	for _, c := range []struct {
		name  string
		lines []string
		want  []string
		err   error
	}{
		{name: "the chain has the first result", want: []string{"u1", "u2", "u3", "u4", "u5", "u6"}, lines: []string{
			askedLine, "u2 u1 assistant " + call("t1"), "u3 u2 assistant " + call("t2"),
			"u5 u3 user " + result("t2"), "u4 u2 user " + result("t1"),
			`u6 u4 assistant "message":{"id":"m2","content":"answer"}`,
		}},
		{name: "the record ends with a result", want: []string{"u1", "u2", "u3", "u4", "u5"}, lines: []string{
			askedLine, "u2 u1 assistant " + call("t1"), "u3 u2 assistant " + call("t2"),
			"u5 u3 user " + result("t2"), "u4 u2 user " + result("t1"),
		}},
		{name: "a call without its result", want: []string{"u1", "u2", "u3", "u4"}, lines: []string{
			askedLine, "u2 u1 assistant " + call("t1"), "u3 u2 assistant " + call("t2"), "u4 u2 user " + result("t1"),
		}},
		{name: "two results of a call", err: agent.ErrHistoryUnreliable, lines: []string{
			askedLine, "u2 u1 assistant " + call("t1"), "u3 u2 assistant " + call("t2"),
			"u4 u2 user " + result("t1"), "u5 u2 user " + result("t1"), "u6 u3 user " + result("t2"),
		}},
	} {
		items, _, err := readRecord(t, transcriptText(c.lines...))
		if got := transcriptIDs(items); !errors.Is(err, c.err) || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, %v, want %v, %v", c.name, got, err, c.want, c.err)
		}
	}
}

// A result is of the call its source made, not of any with the same ID.
func TestTranscriptResultSources(t *testing.T) {
	call := func(message, id string) string {
		return `"message":{"id":"` + message + `","content":[{"type":"tool_use","id":"` + id + `","name":"Read","input":{}}]}`
	}
	result := func(id, source string) string {
		s := `"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"r"}]}`
		if source != "" {
			s = `"sourceToolAssistantUUID":"` + source + `",` + s
		}
		return s
	}
	const answer = `"message":{"id":"m9","content":"answer"}`
	for _, c := range []struct {
		name  string
		lines []string
		want  []string // nil: refused
	}{
		{name: "an ID used again after its result", want: []string{"u1", "u2", "u3", "u4", "u5"}, lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u2"),
			"u4 u3 assistant " + call("m2", "t1"), "u5 u4 user " + result("t1", "u4"),
		}},
		{name: "the same without sources", want: []string{"u1", "u2", "u3", "u4", "u5"}, lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", ""),
			"u4 u3 assistant " + call("m2", "t1"), "u5 u4 user " + result("t1", ""),
		}},
		{name: "an ID used again, its first result off the chain", want: []string{"u1", "u2", "u3", "u4", "u5", "u6", "u7"}, lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 assistant " + call("m1", "t2"),
			"u4 u2 user " + result("t1", "u2"), "u5 u3 user " + result("t2", "u3"),
			"u6 u5 assistant " + call("m2", "t1"), "u7 u6 user " + result("t1", "u6"),
		}},
		{name: "another branch's call with the same ID", want: []string{"u1", "u4", "u5"}, lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u2"),
			"u4 u1 assistant " + call("m2", "t1"), "u5 u4 user " + result("t1", "u4"),
		}},
		{name: "another result on a branch given up", want: []string{"u1", "u2", "u4", "u5"}, lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u2"),
			"u4 u2 user " + result("t1", "u2"), "u5 u4 assistant " + answer,
		}},
		{name: "the source made the call before", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u2"),
			"u4 u3 assistant " + call("m2", "t1"), "u5 u4 user " + result("t1", "u2"),
		}},
		{name: "an ID used again before its result", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 assistant " + call("m2", "t1"),
			"u4 u3 user " + result("t1", "u3"),
		}},
		{name: "the source made another call", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 assistant " + call("m1", "t2"),
			"u4 u3 user " + result("t1", "u3"),
		}},
		{name: "the source is missing", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u99"),
		}},
		{name: "two results on the chain", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t1", "u2"),
			"u4 u3 user " + result("t1", "u2"),
		}},
		{name: "off the chain, the source made another call", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 assistant " + call("m1", "t2"),
			"u4 u2 user " + result("t1", "u3"), "u5 u3 user " + result("t2", "u3"), "u6 u5 assistant " + answer,
		}},
		{name: "off the chain, the source is missing", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 assistant " + call("m1", "t2"),
			"u4 u2 user " + result("t1", "u99"), "u5 u3 user " + result("t2", "u3"), "u6 u5 assistant " + answer,
		}},
		{name: "off the chain, of no call", lines: []string{
			"u2 u1 assistant " + call("m1", "t1"), "u3 u2 user " + result("t9", ""),
			"u4 u2 user " + result("t1", "u2"), "u5 u4 assistant " + answer,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var want error
			if c.want == nil {
				want = agent.ErrHistoryUnreliable
			}
			items, _, err := readRecord(t, transcriptText(append([]string{askedLine}, c.lines...)...))
			if got := transcriptIDs(items); !errors.Is(err, want) || !slices.Equal(got, c.want) {
				t.Errorf("%v, %v, want %v, %v", got, err, c.want, want)
			}
		})
	}
}

// Only a plan's own result is left out, not that of a later call with its ID.
func TestTranscriptPlanIDUsedAgain(t *testing.T) {
	items, _, err := readRecord(t, transcriptText(askedLine,
		`u2 u1 assistant "message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"x","status":"completed"}]}}]}`,
		`u3 u2 user "message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`,
		`u4 u3 assistant "message":{"id":"m2","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}`,
		`u5 u4 user "message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"out"}]}`))
	if got, want := transcriptIDs(items), []string{"u1", "u2", "u4", "u5"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v, want %v", got, err, want)
	}
}

func TestDamagedTranscripts(t *testing.T) {
	for name, record := range map[string][]byte{
		"a damaged line inside": append([]byte("{\"type\":\n"), transcriptText(askedLine, repliedLine)...),
		"an ID used twice":      transcriptText(askedLine, repliedLine, `u9 u1 assistant "message":{"id":"m9","content":"other"}`),
		"a damaged message":     transcriptText(askedLine, `u9 u1 assistant "message":{"id":"m9","content":7}`),
		"through a sidechain":   transcriptText(askedLine, `u2 u1 user "isSidechain":true,"message":{"content":"x"}`, `u3 u2 assistant "message":{"id":"m1","content":"y"}`),
		"messages kept in an unknown way": transcriptText(askedLine, repliedLine,
			`u10 - system "subtype":"compact_boundary","compactMetadata":{"preservedMessages":{"uuids":["u9"]}}`,
			`u11 u10 user "isCompactSummary":true,"message":{"content":"summary"}`),
		"a segment with an unknown field": transcriptText(askedLine, repliedLine,
			`u10 - system "subtype":"compact_boundary","compactMetadata":{"preservedSegment":{"headUuid":"u1","anchorUuid":"u11","tailUuid":"u9","but":["u9"]}}`,
			`u11 u10 user "isCompactSummary":true,"message":{"content":"summary"}`),
	} {
		if items, _, err := readRecord(t, record); !errors.Is(err, agent.ErrHistoryUnreliable) || len(items) > 0 {
			t.Errorf("%s: %d items, %v", name, len(items), err)
		}
	}
	// A line written twice is still one message.
	if items, _, err := readRecord(t, transcriptText(askedLine, askedLine, repliedLine)); err != nil || len(items) != 2 {
		t.Errorf("a line twice: %d items, %v", len(items), err)
	}
}

func TestTranscriptCompactedWithoutSummary(t *testing.T) {
	items, _, err := readRecord(t, transcriptText(askedLine, repliedLine,
		`u10 - system "subtype":"compact_boundary","compactMetadata":{"trigger":"manual"}`,
		`u11 u10 user "message":{"content":"next"}`))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []agent.HistoryItemKind
	for _, it := range items {
		kinds = append(kinds, it.Kind)
	}
	if want := []agent.HistoryItemKind{agent.HistoryMissing, agent.HistoryCompaction, agent.HistoryUser}; !slices.Equal(kinds, want) {
		t.Errorf("items = %v, want %v", kinds, want)
	}
}

func TestLargeTranscriptLine(t *testing.T) {
	out := strings.Repeat("x", 5<<20)
	record := transcriptText(askedLine,
		`u2 u1 assistant "message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}`,
		`u3 u2 user "message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"`+out+`"}]}`)
	items, _, err := readRecord(t, record)
	if err != nil || len(items) != 3 || items[2].Result == nil || items[2].Result.Output != out {
		t.Errorf("%d items, %v", len(items), err)
	}
}

// A last line that is finished while aibo waits is read; what is written during
// the reading is noticed.
func TestTranscriptBeingWritten(t *testing.T) {
	whole := transcriptText(askedLine, repliedLine)
	_, config := transcriptHome(t)
	project := projectName(transcriptWorkspace)
	name := keepTranscript(t, config, project, transcriptID, whole[:len(whole)-20])
	root, err := openProjects(config)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	pauses := 0
	f, tr, err := settledTranscript(context.Background(), root, filepath.Join(project, transcriptID+".jsonl"), transcriptID, []string{transcriptWorkspace},
		func(context.Context) error {
			pauses++
			return os.WriteFile(name, whole, 0o644)
		})
	if err != nil || pauses != 1 {
		t.Fatalf("after %d pauses: %v", pauses, err)
	}
	defer f.Close()

	_, err = tr.hand(context.Background(), f, agent.Discard, func([]agent.HistoryItem) error {
		return os.WriteFile(name, append(bytes.Clone(whole), transcriptText(`u10 u9 user "message":{"content":"more"}`)...), 0o644)
	})
	if !errors.Is(err, agent.ErrHistoryChanging) {
		t.Errorf("written to while read: %v", err)
	}
}

func TestTranscriptVersion(t *testing.T) {
	version := func(record []byte) agent.HistoryVersion {
		_, r, err := readRecord(t, record)
		if err != nil {
			t.Fatal(err)
		}
		return r.Version
	}
	base := transcriptText(askedLine, repliedLine)
	first := version(base)
	if titled := append(bytes.Clone(base), []byte(`{"type":"ai-title","aiTitle":"t","sessionId":"`+transcriptID+`"}`+"\n")...); version(titled) != first {
		t.Error("a title changed the version")
	}
	if version(transcriptText(askedLine, repliedLine, `u10 u9 user "message":{"content":"more"}`)) == first {
		t.Error("another message left the version as it was")
	}
}

func TestTranscriptReadingStops(t *testing.T) {
	a, config := transcriptHome(t)
	keepTranscript(t, config, projectName(transcriptWorkspace), transcriptID, transcriptText(askedLine, repliedLine))
	ref := agent.HistoryRef{ID: transcriptID, Workspace: transcriptWorkspace}
	stop := errors.New("enough")
	if _, err := a.ReadHistory(context.Background(), ref, func([]agent.HistoryItem) error { return stop }); err != stop {
		t.Errorf("yield's error came back as %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := a.ReadHistory(ctx, ref, func([]agent.HistoryItem) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled during the reading: %v", err)
	}
	if _, err := a.ReadHistory(ctx, ref, func([]agent.HistoryItem) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled before the reading: %v", err)
	}
	if _, err := a.ListHistory(ctx, agent.HistoryQuery{Workspace: transcriptWorkspace}); !errors.Is(err, context.Canceled) {
		t.Errorf("a list canceled: %v", err)
	}
}
