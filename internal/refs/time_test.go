package refs

import (
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/model"
)

// The times of an imported session's messages are zero when its source gave
// none, as OpenCode's replay does.

func sameName(tool string) string { return tool }

// timed is a user message, two tool calls and a reply, all of one time.
func timed(at time.Time) []model.Message {
	return []model.Message{
		{Seq: 1, Kind: model.UserMessage, Text: "needle question", CreatedAt: at},
		{Seq: 2, Kind: model.ToolCall, Tool: &model.Tool{Name: "read", Output: "one", Done: true}, CreatedAt: at},
		{Seq: 3, Kind: model.ToolCall, Tool: &model.Tool{Name: "read", Output: "two", Done: true}, CreatedAt: at},
		{Seq: 4, Kind: model.AgentReply, Text: "answer", CreatedAt: at},
	}
}

func TestReferenceTimes(t *testing.T) {
	known := time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local)
	for _, c := range []struct {
		name        string
		at          time.Time
		stamp, span string
	}{
		{"known", known, " · 2026-03-04 05:06", "（2026-03-04 05:06–05:06）"},
		{"none", time.Time{}, "", ""},
		// As the store reads it back.
		{"none, stored", time.UnixMilli(time.Time{}.UnixMilli()), "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ms := timed(c.at)
			ref := model.Reference{ID: "r1", From: 1, To: 4, Count: 4}
			page := func(ms []model.Message, tools bool) string {
				t.Helper()
				r := ref
				r.From = ms[0].Seq
				read, err := ReadPage(ReadRequest{Ref: r, Messages: ms, Tools: tools, AgentName: "OpenCode", ToolName: sameName, Budgets: DefaultBudgets})
				if err != nil {
					t.Fatal(err)
				}
				return read.Text
			}
			one, err := ReadMessage(MessageRequest{Ref: ref, Message: &ms[3], Seq: 4, AgentName: "OpenCode", ToolName: sameName, Budgets: DefaultBudgets})
			if err != nil {
				t.Fatal(err)
			}
			found, err := Search(SearchRequest{Refs: []Searched{{Ref: ref, Messages: ms, AgentName: "OpenCode"}}, Query: "needle", ToolName: sameName})
			if err != nil {
				t.Fatal(err)
			}
			brief := Brief(BriefInput{ID: "r1", SourceTitle: "title", SourceAgent: "OpenCode", Messages: ms, ToolName: sameName})
			for _, r := range []struct{ what, text, line string }{
				{"page, user message", page(ms, false), "### [1] 用户" + c.stamp},
				{"page, reply", page(ms, false), "### [4] OpenCode 回复" + c.stamp},
				{"page, folded run", page(ms, false), "### [2–3] 2 次工具调用（已省略结果）" + c.stamp},
				{"page, one folded call", page(ms[2:], false), "### [3] 工具调用（已省略结果）" + c.stamp},
				{"page, tool call", page(ms, true), "### [2] 工具调用" + c.stamp},
				{"message", one.Text, "### [4] OpenCode 回复" + c.stamp},
				{"search", found, "- r1 #1 用户" + c.stamp},
				{"brief", brief, "- 范围：#1–#4，共 4 条消息" + c.span},
			} {
				if !strings.Contains(r.text, "\n"+r.line+"\n") {
					t.Errorf("%s: no line %q in:\n%s", r.what, r.line, r.text)
				}
				if strings.Contains(r.text, "0001-01-01") {
					t.Errorf("%s shows a zero time:\n%s", r.what, r.text)
				}
			}
		})
	}
}

func TestTimeSpan(t *testing.T) {
	var none time.Time
	a := time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local)
	for _, c := range []struct {
		from, to time.Time
		want     string
	}{
		{a, a.Add(time.Hour), "（2026-03-04 05:06–06:06）"},
		{a, a.AddDate(0, 0, 1), "（2026-03-04 05:06 – 2026-03-05 05:06）"},
		{none, a, "（2026-03-04 05:06）"},
		{a, none, "（2026-03-04 05:06）"},
		{none, none, ""},
	} {
		if got := timeSpan(c.from, c.to); got != c.want {
			t.Errorf("timeSpan(%v, %v) = %q, want %q", c.from, c.to, got, c.want)
		}
	}
}
