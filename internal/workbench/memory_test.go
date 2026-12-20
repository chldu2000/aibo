package workbench_test

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// recount counts a session's content from its messages, as MemoryStats
// says it does.
func recount(msgs []model.Message, want *workbench.MemoryStats) int64 {
	var n int64
	for _, m := range msgs {
		n += int64(len(m.Text) + len(m.Thinking))
		want.TextBytes += int64(len(m.Text))
		want.ThinkingBytes += int64(len(m.Thinking))
		want.RawBytes += int64(len(m.Raw))
		if m.Tool != nil {
			want.ToolInputBytes += int64(len(m.Tool.Input))
			want.ToolOutputBytes += int64(len(m.Tool.Output))
			n += int64(len(m.Tool.Input) + len(m.Tool.Output))
		}
		n += recount(m.Children, want)
	}
	return n
}

// checkStats opens the sessions (Messages), then compares MemoryStats with
// a count of their messages.
func checkStats(t *testing.T, b *bench, want workbench.MemoryStats, ids ...string) {
	t.Helper()
	var bytes int64
	var msgs int
	for _, id := range ids {
		m, err := b.Messages(id)
		if err != nil {
			t.Fatal(err)
		}
		msgs += len(m)
		bytes += recount(m, &want)
	}
	want.Messages, want.ContentBytes, want.ContentTracked = msgs, bytes, true
	if got := b.MemoryStats(); got != want {
		t.Fatalf("stats %+v, want %+v", got, want)
	}
}

// openTracked opens a workbench that tracks memory, as the profiler's does.
func openTracked(t *testing.T, dir string, sc *script) *bench {
	t.Helper()
	return openWith(t, dir, sc.respond, workbench.Options{TrackMemory: true})
}

// TestMemoryStats follows the counts through a turn with every kind of
// content, a restart that loads the history again, sessions opened in
// turn, and a deletion.
func TestMemoryStats(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := openTracked(t, dir, sc)
	_, x := newSession(t, b)
	// New this launch: loaded, empty, no Agent yet.
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1}, x.ID)

	if err := b.Send(x.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ReplyDelta{ReplyID: "r", Text: "héllo ", Raw: json.RawMessage(`{"delta":"hello"}`)}, agent.ThinkingDelta{ReplyID: "r", Text: "hmm"})
	b.waitFor(t, "the thinking", func() bool { return b.MemoryStats().ThinkingBytes == 3 })
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1, ActiveAgents: 1, RunningTurns: 1}, x.ID)

	sc.emit(agent.ReplyDelta{ReplyID: "r", Text: "world"},
		agent.ToolStarted{ToolID: "t", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
		agent.ToolOutputDelta{ToolID: "t", Text: "a.txt\n"},
		agent.ToolStarted{ToolID: "c", Parent: "t", Name: "Read"},
		agent.ReplyDelta{ReplyID: "cr", Parent: "t", Text: "child words"},
		agent.ToolFinished{ToolID: "t", Output: strings.Repeat("o", 100)},
		agent.PlanUpdated{PlanID: "p", Items: []agent.PlanItem{{Text: "step one"}}},
		agent.ReplyDone{ReplyID: "r", Text: "hello world, whole", Raw: json.RawMessage(`{"done":true}`)})
	sc.endTurn()
	b.idle(t, x.ID)
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1, ActiveAgents: 1}, x.ID)
	if s := b.MemoryStats(); s.ContentBytes < 100 || s.Messages != 4 || s.RawBytes != 13 || s.ToolOutputBytes != 100 {
		t.Fatalf("after the turn: %+v", s)
	}
	_, y := newSession(t, b)
	b.Close()

	// Restarted, nothing is loaded until a session is opened.
	b = openTracked(t, dir, sc)
	defer b.Close()
	if s := b.MemoryStats(); s != (workbench.MemoryStats{ContentTracked: true}) {
		t.Fatalf("before any session is opened: %+v", s)
	}
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1}, x.ID)
	// Opening the sessions in turn, again and again, counts each once.
	for range 3 {
		checkStats(t, b, workbench.MemoryStats{LoadedSessions: 2}, x.ID, y.ID)
		checkStats(t, b, workbench.MemoryStats{LoadedSessions: 2}, y.ID, x.ID)
	}
	// Shown once a window shows it, with its messages loaded.
	b.Close()
	b = openTracked(t, dir, sc)
	defer b.Close()
	b.Viewing("win", x.ID)
	if b.Showing(x.ID) {
		t.Fatal("showing before the messages are loaded")
	}
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 2}, x.ID, y.ID)
	if !b.Showing(x.ID) || b.Showing(y.ID) {
		t.Fatal("Showing does not follow Viewing")
	}
	b.Viewing("win", "")
	if b.Showing(x.ID) {
		t.Fatal("showing after the window let go")
	}
	if err := b.DeleteSession(x.ID); err != nil {
		t.Fatal(err)
	}
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1}, y.ID)
}

// TestMemoryStatsWhileStreaming samples from other goroutines while a
// reply streams, as the profiler does (run with -race).
func TestMemoryStatsWhileStreaming(t *testing.T) {
	sc := newScript()
	b := openTracked(t, t.TempDir(), sc)
	defer b.Close()
	_, x := newSession(t, b)
	if err := b.Send(x.ID, "go"); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			// Each sampler sees the content only grow.
			var last int64
			for !stop.Load() {
				s := b.MemoryStats()
				if s.ContentBytes < last {
					t.Errorf("content went down while streaming: %d after %d", s.ContentBytes, last)
				}
				last = s.ContentBytes
			}
		})
	}
	for range 200 {
		sc.emit(agent.ReplyDelta{ReplyID: "r", Text: "0123456789"})
	}
	sc.endTurn()
	b.idle(t, x.ID)
	stop.Store(true)
	wg.Wait()
	checkStats(t, b, workbench.MemoryStats{LoadedSessions: 1, ActiveAgents: 1}, x.ID)
	if s := b.MemoryStats(); s.ContentBytes != 2+2000 {
		t.Fatalf("content %d, want 2002", s.ContentBytes)
	}
}

// TestMemoryStatsUntracked is an ordinary launch's workbench: the counts
// that cost nothing are there, but no message is measured and no size is
// kept, through a turn and a reload.
func TestMemoryStatsUntracked(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := open(t, dir, sc.respond)
	_, x := newSession(t, b)
	if err := b.Send(x.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ReplyDelta{ReplyID: "r", Text: "words"},
		agent.ToolStarted{ToolID: "t", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
		agent.ToolStarted{ToolID: "c", Parent: "t", Name: "Read"},
		agent.ToolFinished{ToolID: "t", Output: "out"},
		agent.ReplyDone{ReplyID: "r", Text: "words"})
	sc.endTurn()
	b.idle(t, x.ID)
	check := func(when string) {
		t.Helper()
		msgs, err := b.Messages(x.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := workbench.MemoryStats{LoadedSessions: 1, Messages: len(msgs), ActiveAgents: b.MemoryStats().ActiveAgents}
		if s := b.MemoryStats(); s != want || len(msgs) < 3 {
			t.Fatalf("%s: stats %+v, want %+v", when, s, want)
		}
		if sizes, content := workbench.MeasuredSizes(b.Workbench, x.ID); sizes != 0 || content != 0 {
			t.Fatalf("%s: %d sizes kept, %d bytes counted", when, sizes, content)
		}
	}
	check("after a turn")
	b.Close()
	b = open(t, dir, sc.respond)
	defer b.Close()
	check("after a reload")
}
