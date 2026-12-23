package workbench_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestLateBackgroundResultSurvivesEviction(t *testing.T) {
	b, sc, ids, advance := historyBench(t)
	id := ids[0]
	b.SelectSession("main", id)
	if err := b.Send(id, "run"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ToolStarted{NativeThread: "thread", ToolID: "cmd", Name: "shell"},
		agent.ToolOutputDelta{ToolID: "cmd", Text: "partial"}, agent.TurnEnded{})
	b.idle(t, id)
	for _, other := range ids[1:7] {
		b.SelectSession("main", other)
	}
	advance(6 * time.Minute)
	b.SelectSession("main", ids[7])
	if b.MemoryStats().Messages != 2 {
		t.Fatal("evicted before the background command finished")
	}
	exit := 7
	finished := make(chan struct{}, 1)
	defer b.Subscribe(func(c workbench.Change) {
		if c.SessionID == id && c.Message != nil && c.Message.Tool != nil && c.Message.Tool.Done {
			finished <- struct{}{}
		}
	})()
	sc.emit(agent.ToolFinished{NativeThread: "thread", ToolID: "cmd", Output: "final",
		ExitCode: &exit, IsError: true, Raw: []byte(`{"result":7}`)})
	sc.endTurn()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("missing background result")
	}
	if b.MemoryStats().Messages != 0 {
		t.Error("completed history still pinned")
	}
	reopened := open(t, b.dir, newScript().respond)
	defer reopened.Close()
	for _, w := range []*bench{b, reopened} {
		m := w.messages(t, id)[1]
		if m.State != model.Done || !m.Tool.Done || m.Tool.Output != "final" || !m.Tool.IsError ||
			m.Tool.ExitCode == nil || *m.Tool.ExitCode != exit || string(m.Raw) != `{"result":7}` {
			t.Fatalf("lost background result: %+v", m)
		}
	}
}

func historyBench(t *testing.T) (*bench, *script, []string, func(time.Duration)) {
	t.Helper()
	sc := newScript()
	var elapsed atomic.Int64
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{
		TrackMemory: true,
		Now:         func() time.Time { return time.Unix(1000, elapsed.Load()) },
	})
	t.Cleanup(func() { b.Close() })
	ids := make([]string, 8)
	for i := range ids {
		_, s := newSession(t, b)
		ids[i] = s.ID
	}
	return b, sc, ids, func(d time.Duration) { elapsed.Add(int64(d)) }
}

func TestHistoryGraceAndReload(t *testing.T) {
	b, sc, ids, advance := historyBench(t)
	id := ids[0]
	b.SelectSession("main", id)
	converse(t, b, sc, id, "hello", "reply")
	before := b.MemoryStats()
	turns := b.TurnEnds(id)
	for _, other := range ids[1:7] {
		b.SelectSession("main", other)
	}
	advance(5*time.Minute - time.Second)
	b.SelectSession("main", ids[7])
	if b.MemoryStats() != before {
		t.Fatal("evicted inside grace period")
	}
	advance(time.Second)
	b.SelectSession("main", ids[1]) // refresh the second oldest
	if got := b.MemoryStats(); got.LoadedSessions != 6 || got.ContentBytes != 0 || got.Messages != 0 {
		t.Fatal(got)
	}
	if got := b.LastWords(id); got != "reply" || b.MemoryStats().Messages != 0 {
		t.Fatal("preview reloaded history or lost the reply", got)
	}
	if st := b.Status(id); !st.Connected || !st.Unread {
		t.Fatal("lost native connection or unread state", st)
	}
	b.SelectSession("main", id)
	if got := b.messages(t, id); len(got) != 2 || got[1].Text != "reply" || b.MemoryStats().ContentBytes != before.ContentBytes {
		t.Fatal("reload lost messages or counts", got)
	}
	if got := b.TurnEnds(id); len(got) != 1 || got[0].AfterSeq != turns[0].AfterSeq {
		t.Fatal("lost turn marker", got)
	}
	converse(t, b, sc, id, "again", "ok")
	if got := b.messages(t, id); len(got) != 4 || got[3].Seq != 4 {
		t.Fatal("continuation lost ordering", got)
	}
}

func TestHistoryRunningAndCompletion(t *testing.T) {
	b, sc, ids, advance := historyBench(t)
	id := ids[0]
	b.SelectSession("main", id)
	if err := b.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ReplyDelta{ReplyID: "r", Text: "partial"})
	b.waitFor(t, "partial", func() bool { return b.MemoryStats().Messages == 2 })
	b.SelectSession("main", ids[1])
	advance(6 * time.Minute)
	for _, other := range ids[2:] {
		b.SelectSession("main", other)
	}
	if b.MemoryStats().Messages != 2 {
		t.Fatal("evicted during turn")
	}
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "complete"})
	sc.endTurn()
	b.waitFor(t, "eviction on completion", func() bool { return b.MemoryStats().Messages == 0 })
	if got := b.messages(t, id); len(got) != 2 || got[1].Text != "complete" {
		t.Fatal("lost final reply", got)
	}
}
