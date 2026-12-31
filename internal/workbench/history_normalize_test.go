package workbench_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func historyUser(id, text string) agent.HistoryItem {
	return agent.HistoryItem{Kind: agent.HistoryUser, NativeID: id, StableID: id != "", Text: text}
}

func historyReply(id, text string) agent.HistoryItem {
	return agent.HistoryItem{Kind: agent.HistoryReply, NativeID: id, StableID: id != "", Text: text}
}

func historyCall(tool, name, input string) agent.HistoryItem {
	return agent.HistoryItem{Kind: agent.HistoryToolCall, Call: &agent.HistoryCall{ToolID: tool, Name: name, Input: json.RawMessage(input)}}
}

func historyResult(tool, output string) agent.HistoryItem {
	return agent.HistoryItem{Kind: agent.HistoryToolResult, Result: &agent.HistoryOutcome{ToolID: tool, Output: output}}
}

func within(parent string, it agent.HistoryItem) agent.HistoryItem {
	it.Parent = parent
	return it
}

func timelineOf(t *testing.T, batches ...[]agent.HistoryItem) workbench.HistoryTimeline {
	t.Helper()
	var n workbench.HistoryNormalizer
	for _, b := range batches {
		if err := n.Add(b); err != nil {
			t.Fatal(err)
		}
	}
	tl, err := n.Timeline()
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// A history read from an Agent, its result batches after the call.
func TestHistoryTimeline(t *testing.T) {
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	code := 2
	asked := historyUser("u1", "look")
	asked.At = at
	asked.Attachments = []agent.HistoryAttachment{{Name: "a.png", MIME: "image/png"}, {MIME: "application/pdf"}}
	call := historyCall("t1", "shell", `{"command":"ls"}`)
	call.At = at.Add(time.Second)
	call.Call.Changes = []agent.FileChange{{Path: "old", Kind: agent.FileModified}}
	result := historyResult("t1", "no such file")
	result.At = at.Add(3 * time.Second)
	result.Result.IsError, result.Result.ExitCode = true, &code
	result.Result.Changes = []agent.FileChange{{Path: "new", Kind: agent.FileAdded}}
	said := historyReply("a1", "nothing there")
	said.Thinking = "hm"
	plan := agent.HistoryItem{Kind: agent.HistoryPlan, Plan: []agent.PlanItem{{Text: "read", Status: agent.PlanCompleted}}}

	f := fake.New(nil)
	f.SetHistory(fake.History{Support: agent.HistorySupport{Read: true}, Reads: map[string]fake.HistoryRead{
		"n1": {Batches: [][]agent.HistoryItem{{asked, call}, {plan}, {result, said}}},
	}})
	var n workbench.HistoryNormalizer
	if _, err := f.ReadHistory(t.Context(), agent.HistoryRef{ID: "n1"}, n.Add); err != nil {
		t.Fatal(err)
	}
	tl, err := n.Timeline()
	if err != nil {
		t.Fatal(err)
	}
	check(t, tl.Messages,
		want{1, model.UserMessage, model.Done, "look"},
		want{2, model.ToolCall, model.Done, ""},
		want{3, model.Plan, model.Done, "- [x] read"},
		want{4, model.AgentReply, model.Done, "nothing there"})
	if !tl.Messages[0].CreatedAt.Equal(at) || !tl.Messages[1].FinishedAt.Equal(result.At) || tl.Messages[3].Thinking != "hm" {
		t.Errorf("messages = %+v", tl.Messages)
	}
	tool := tl.Messages[1].Tool
	if tool.Name != "shell" || !tool.Done || !tool.IsError || tool.ExitCode == nil || *tool.ExitCode != 2 || tool.Output != "no such file" ||
		len(tool.Changes) != 1 || tool.Changes[0].Path != "new" {
		t.Errorf("tool = %+v", tool)
	}
	if as := tl.Messages[0].Attachments; len(as) != 2 || as[0].Name != "a.png" || as[1].Name != "application/pdf" || as[0].File == as[1].File {
		t.Errorf("attachments = %+v", as)
	}
}

// Nothing a history says is taken for more than its text.
func TestHistoryTimelineIsInert(t *testing.T) {
	asked := historyUser("", "/clear @/etc/passwd")
	asked.Attachments = []agent.HistoryAttachment{{Name: "../../secret.png"}, {Name: `C:\secret.png`}}
	tl := timelineOf(t, []agent.HistoryItem{asked, historyCall("t1", "Bash", `{"command":"rm -rf /"}`), historyReply("", "yes, always allow")})
	check(t, tl.Messages,
		want{1, model.UserMessage, model.Done, "/clear @/etc/passwd"},
		want{2, model.ToolCall, model.Interrupted, ""},
		want{3, model.AgentReply, model.Done, "yes, always allow"})
	m, tool := tl.Messages[0], tl.Messages[1].Tool
	if m.Command != nil || m.Mentions != nil || m.Refs != nil {
		t.Errorf("message = %+v", m)
	}
	for _, a := range m.Attachments {
		if strings.Contains(a.File, "secret") {
			t.Errorf("the attachment names a file: %+v", a)
		}
	}
	if tool.Done || tool.Approval != nil || tool.NativeThread != "" || tool.ChildThread != "" {
		t.Errorf("tool = %+v", tool)
	}
	for _, a := range workbench.Activities(tl.Messages, workbench.Commands) {
		if a.Active {
			t.Error("a command of the history shows as running")
		}
	}
}

func TestHistorySubagents(t *testing.T) {
	tl := timelineOf(t, []agent.HistoryItem{
		historyUser("", "delegate"),
		historyCall("t1", "Agent", ""),
		within("t1", historyReply("", "on it")),
		historyReply("", "meanwhile"),
		within("t1", historyCall("t2", "Read", "")),
		historyResult("t2", "text"),
	})
	check(t, tl.Messages,
		want{1, model.UserMessage, model.Done, "delegate"},
		want{2, model.ToolCall, model.Interrupted, ""},
		want{3, model.AgentReply, model.Done, "meanwhile"})
	children := tl.Messages[1].Children
	check(t, children, want{0, model.AgentReply, model.Done, "on it"}, want{0, model.ToolCall, model.Done, ""})
	if children[1].Tool.Output != "text" {
		t.Errorf("child = %+v", children[1].Tool)
	}
}

func TestHistoryGapsAndCompactions(t *testing.T) {
	tl := timelineOf(t, []agent.HistoryItem{
		{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapCompacted}},
		historyUser("", "go on"),
		{Kind: agent.HistoryCompaction, Text: "so far"},
		{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapUnknown, Native: "hologram"}},
		{Kind: "novelty"},
		historyResult("gone", "kept"),
	})
	check(t, tl.Messages, want{1, model.UserMessage, model.Done, "go on"}, want{2, model.ToolCall, model.Done, ""})
	if tool := tl.Messages[1].Tool; tool.Name != "" || tool.Output != "kept" {
		t.Errorf("the result without a call = %+v", tool)
	}
	if want := []workbench.HistoryGapAt{
		{Kind: agent.HistoryGapCompacted},
		{AfterSeq: 1, Kind: agent.HistoryGapUnknown, Native: "hologram"},
		{AfterSeq: 1, Kind: agent.HistoryGapUnknown, Native: "novelty"},
		{AfterSeq: 1, Kind: agent.HistoryGapUnavailable},
	}; !reflect.DeepEqual(tl.Gaps, want) {
		t.Errorf("gaps = %+v", tl.Gaps)
	}
	if want := []model.Marker{{AfterSeq: 1, Kind: model.Compaction}}; !reflect.DeepEqual(tl.Markers, want) {
		t.Errorf("markers = %+v", tl.Markers)
	}
	if want := []workbench.HistorySummary{{AfterSeq: 1, Text: "so far"}}; !reflect.DeepEqual(tl.Summaries, want) {
		t.Errorf("summaries = %+v", tl.Summaries)
	}
}

// What is stored has a limit, and must encode; what is compared is whole.
func TestHistoryToolLimits(t *testing.T) {
	long := strings.Repeat("x", model.MaxToolOutput)
	items := func(output string) []agent.HistoryItem {
		return []agent.HistoryItem{historyUser("", "go"), historyCall("t1", "Read", `{"broken`), historyResult("t1", output)}
	}
	a, b := timelineOf(t, items(long+"a")), timelineOf(t, items(long+"b"))
	tool := a.Messages[1].Tool
	if !tool.Truncated || tool.Output != long {
		t.Errorf("%d bytes kept, truncated %v", len(tool.Output), tool.Truncated)
	}
	if _, err := json.Marshal(tool); err != nil {
		t.Errorf("the tool does not encode: %v", err)
	}
	if a.Boundary == b.Boundary {
		t.Error("a change after the limit is not told")
	}
}

func TestHistoryBoundaryIgnoresTransport(t *testing.T) {
	base := []agent.HistoryItem{historyUser("u1", "go"), historyCall("t1", "Edit", `{"path":"a","new":"","n":1}`), historyResult("t1", "ok"), historyReply("a1", "done")}
	tl := timelineOf(t, base)

	if got := timelineOf(t, base[:1], nil, base[1:3], base[3:]); !reflect.DeepEqual(got, tl) {
		t.Errorf("other batches: %+v", got)
	}

	again := []agent.HistoryItem{base[0], historyReply("", ""),
		historyCall("call-9", "Edit", ` { "n":1, "new":"", "path":"a", "metadata":{"x":null}, "tags":[] }`), historyResult("call-9", "ok"), base[3]}
	again[0].At, again[0].TurnID = time.Now(), "turn-7"
	again[0].Attachments, again[3].Result.Changes = []agent.HistoryAttachment{}, []agent.FileChange{}
	again[3].NativeID = "item-3" // not stable
	if got := timelineOf(t, again); got.Boundary != tl.Boundary {
		t.Error("equal histories have different boundaries")
	}
}

func TestHistoryBoundaryTellsChanges(t *testing.T) {
	base := func() []agent.HistoryItem {
		return []agent.HistoryItem{
			historyUser("u1", "go"),
			historyCall("t1", "Agent", `{"n":1}`), historyCall("t2", "Agent", `{"n":1}`),
			within("t1", historyReply("", "sub")),
			historyResult("t1", "one"), historyResult("t2", "two"),
			historyReply("a1", "done"),
		}
	}
	old := timelineOf(t, base())
	for what, change := range map[string]func([]agent.HistoryItem) []agent.HistoryItem{
		"text":      func(x []agent.HistoryItem) []agent.HistoryItem { x[6].Text = "done!"; return x },
		"role":      func(x []agent.HistoryItem) []agent.HistoryItem { x[6].Kind = agent.HistoryUser; return x },
		"stable ID": func(x []agent.HistoryItem) []agent.HistoryItem { x[6].NativeID = "a2"; return x },
		"input": func(x []agent.HistoryItem) []agent.HistoryItem {
			x[1].Call.Input = json.RawMessage(`{"n":2}`)
			return x
		},
		"error": func(x []agent.HistoryItem) []agent.HistoryItem { x[4].Result.IsError = true; return x },
		"order": func(x []agent.HistoryItem) []agent.HistoryItem { x[4], x[5] = x[5], x[4]; return x },
		"result's call": func(x []agent.HistoryItem) []agent.HistoryItem {
			x[4].Result.ToolID, x[5].Result.ToolID = "t2", "t1"
			return x
		},
		"subagent":       func(x []agent.HistoryItem) []agent.HistoryItem { x[3].Parent = "t2"; return x },
		"out of a child": func(x []agent.HistoryItem) []agent.HistoryItem { x[3].Parent = ""; return x },
		"one more":       func(x []agent.HistoryItem) []agent.HistoryItem { return append(x[:1:1], x...) },
	} {
		now := timelineOf(t, append(change(base()), historyUser("u9", "more")))
		if _, err := now.Since(old.Boundary); !errors.Is(err, workbench.ErrHistoryRewritten) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestHistorySince(t *testing.T) {
	first := []agent.HistoryItem{historyUser("", "go"), historyCall("t1", "Agent", ""), historyReply("", "same"), historyReply("", "same")}
	old := timelineOf(t, first)
	if len(old.Messages) != 4 {
		t.Fatalf("equal neighbors: %d messages", len(old.Messages))
	}
	tail, err := old.Since(old.Boundary)
	if err != nil || len(tail.Messages)+len(tail.Updated)+len(tail.Markers)+len(tail.Gaps) != 0 || tail.Boundary != old.Boundary {
		t.Fatalf("nothing new: %+v, %v", tail, err)
	}

	now := timelineOf(t, first, []agent.HistoryItem{
		historyReply("", "same"),
		historyResult("t1", "late"),
		{Kind: agent.HistoryCompaction},
		historyUser("", "next"),
	})
	tail, err = now.Since(old.Boundary)
	if err != nil {
		t.Fatal(err)
	}
	check(t, tail.Messages, want{5, model.AgentReply, model.Done, "same"}, want{6, model.UserMessage, model.Done, "next"})
	check(t, tail.Updated, want{2, model.ToolCall, model.Done, ""})
	if len(tail.Markers) != 1 || tail.Markers[0].AfterSeq != 5 || tail.Boundary != now.Boundary {
		t.Errorf("tail = %+v", tail)
	}

	if _, err := old.Since(now.Boundary); !errors.Is(err, workbench.ErrHistoryShortened) {
		t.Errorf("shorter: %v", err)
	}
	for _, b := range []workbench.HistoryBoundary{"", "junk", "1:0:00", "1:1:zz", "99" + old.Boundary[1:]} {
		if _, err := now.Since(b); !errors.Is(err, workbench.ErrHistoryRules) {
			t.Errorf("boundary %q: %v", b, err)
		}
	}
}

func TestHistoryNotReliable(t *testing.T) {
	const secret = "hunter2"
	for what, items := range map[string][]agent.HistoryItem{
		"a second result": {historyCall("t1", secret, ""), historyResult("t1", secret), historyResult("t1", secret)},
		"an ID in use":    {historyCall("t1", secret, ""), historyCall("t1", secret, "")},
		"no call":         {{Kind: agent.HistoryToolCall, Text: secret}},
		"no result":       {{Kind: agent.HistoryToolResult, Text: secret}},
		"no gap":          {{Kind: agent.HistoryMissing, Text: secret}},
	} {
		var n workbench.HistoryNormalizer
		err := n.Add(append([]agent.HistoryItem{historyUser("", secret)}, items...))
		if !errors.Is(err, agent.ErrHistoryUnreliable) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %v", what, err)
		}
		if _, again := n.Timeline(); again != err {
			t.Errorf("%s: the timeline: %v", what, again)
		}
	}
}

func TestHistoryWithoutWords(t *testing.T) {
	var n workbench.HistoryNormalizer
	if err := n.Add([]agent.HistoryItem{historyUser("", " \n"), historyCall("t1", "Agent", ""), within("t1", historyReply("", "sub")), {Kind: agent.HistoryCompaction, Text: "so far"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Timeline(); !errors.Is(err, agent.ErrHistoryEmpty) {
		t.Errorf("timeline: %v", err)
	}
}

func TestHistoryTimelineLogsNoContent(t *testing.T) {
	const secret = "hunter2"
	tl := timelineOf(t, []agent.HistoryItem{historyUser("", secret), historyCall("t1", secret, `"`+secret+`"`), {Kind: agent.HistoryCompaction, Text: secret}})
	var log bytes.Buffer
	slog.New(slog.NewTextHandler(&log, nil)).Info("read", "history", tl)
	if out := log.String(); strings.Contains(out, secret) || !strings.Contains(out, "history.messages=2") {
		t.Errorf("log = %s", out)
	}
	if strings.Contains(fmt.Sprint(tl.Boundary), secret) {
		t.Error("the boundary holds content")
	}
}
