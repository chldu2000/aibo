package workbench_test

import (
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestInterleavedStreamSnapshots(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := openTracked(t, dir, sc)
	_, s := newSession(t, b)
	before := make(chan model.Message, 32)
	b.Subscribe(func(c workbench.Change) {
		if c.Message != nil && c.Message.State == model.Streaming {
			before <- *c.Message
		}
	})
	if err := b.Send(s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	replacement := "xy"
	sc.emit(
		agent.ReplyDelta{ReplyID: "r", Text: "a"},
		agent.ThinkingDelta{ReplyID: "r", Text: "思"},
		agent.ReplyDelta{ReplyID: "r", Text: "b"},
		agent.ToolStarted{ToolID: "t", Name: "shell"},
		agent.ToolOutputDelta{ToolID: "t", Text: "a"},
		agent.ToolOutputDelta{ToolID: "t", Text: "b"},
		agent.ReplyDelta{Parent: "t", ReplyID: "r", Text: "1"},
		agent.ReplyDelta{Parent: "t", ReplyID: "r", Text: "2"},
		agent.ReplyDelta{Parent: "t", ReplyID: "other", Text: "other"},
		agent.ThinkingDelta{Parent: "t", ReplyID: "r", Text: "A"},
		agent.ThinkingDelta{Parent: "t", ReplyID: "r", Text: "B"},
		agent.ReplyDelta{Parent: "t", ReplyID: "r", Text: "3"},
		agent.ReplyDone{Parent: "t", ReplyID: "r"},
		agent.ToolUpdated{ToolID: "t", Output: &replacement},
		agent.ToolOutputDelta{ToolID: "t", Text: "z"},
		agent.ToolFinished{ToolID: "t", KeepStreamedOutput: true},
		agent.ReplyDelta{ReplyID: "r", Text: "c"},
		agent.ThinkingDelta{ReplyID: "r", Text: "考"},
		agent.ReplyDone{ReplyID: "r", Text: "final"},
	)
	sc.endTurn()
	b.idle(t, s.ID)
	checkFinal := func(b *bench) {
		t.Helper()
		ms := b.messages(t, s.ID)
		if len(ms) != 3 || ms[1].Text != "final" || ms[1].Thinking != "思考" ||
			ms[2].Tool.Output != "xyz" || len(ms[2].Children) != 2 ||
			ms[2].Children[0].Text != "123" || ms[2].Children[0].Thinking != "AB" ||
			ms[2].Children[1].Text != "other" {
			t.Fatalf("wrong final messages: %+v", ms)
		}
	}
	checkFinal(b)
	b.Close()
	close(before)
	var reply, child, tool bool
	for m := range before {
		reply = reply || m.Text == "ab" && m.Thinking == "思"
		tool = tool || m.Tool != nil && m.Tool.Output == "ab"
		child = child || len(m.Children) == 1 && m.Children[0].Text == "12"
	}
	if !reply || !child || !tool {
		t.Fatalf("missing original snapshots: reply=%v child=%v tool=%v", reply, child, tool)
	}
	reloaded := openTracked(t, dir, newScript())
	defer reloaded.Close()
	checkFinal(reloaded)
}

func TestStreamTruncationAndInterruption(t *testing.T) {
	sc := newScript()
	b := openTracked(t, t.TempDir(), sc)
	defer b.Close()
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("x", model.MaxToolOutput-1)
	sc.emit(
		agent.ToolStarted{ToolID: "t", Name: "shell"},
		agent.ToolOutputDelta{ToolID: "t", Text: want[:10]},
		agent.ToolOutputDelta{ToolID: "t", Text: want[10:]},
		agent.ToolOutputDelta{ToolID: "t", Text: "汉"},
		agent.ToolOutputDelta{ToolID: "t", Text: "x"},
		agent.ToolFinished{ToolID: "t", KeepStreamedOutput: true},
		agent.ReplyDelta{ReplyID: "r", Text: "foo"},
		agent.ReplyDelta{ReplyID: "r", Text: "bar"},
	)
	b.waitFor(t, "reply", func() bool {
		ms := b.messages(t, s.ID)
		return len(ms) == 3 && ms[2].Text == "foobar"
	})
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	ms := b.messages(t, s.ID)
	if !ms[1].Tool.Truncated || ms[1].Tool.Output != want || ms[2].State != model.Interrupted || ms[2].Text != "foobar" {
		t.Fatal("truncated output or interrupted reply changed")
	}
}
