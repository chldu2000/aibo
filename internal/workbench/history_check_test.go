package workbench_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/chldu2000/aibo/internal/workbench"
)

// native is the native session "a" as its Agent records it, for aibo's turns
// and for those of a terminal.
type native struct {
	b       *bench
	ws      model.Workspace
	support agent.HistorySupport

	mu sync.Mutex
	// deaf leaves aibo's turns out, as if they were not written yet.
	deaf bool
	// record is how aibo's turns are recorded, as exchange does when nil.
	record func(text string) []agent.HistoryItem
	items  []agent.HistoryItem
}

// nativeBench is a workbench whose session x was imported from "a", which has
// four items that make the messages 1 to 3.
func nativeBench(t *testing.T, support agent.HistorySupport, now ...func() time.Time) (*native, model.Session) {
	t.Helper()
	n := &native{support: support}
	n.b = open(t, t.TempDir(), n.respond, now...)
	t.Cleanup(func() { n.b.Close() })
	var err error
	if n.ws, err = n.b.AddWorkspace(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	n.add(historyUser("", "ask a"), historyCall("t", "ls", `{}`), historyResult("t", "files"), historyReply("", "answer a"))
	return n, importOne(t, n.b, n.ws, "a")
}

// respond echoes, and records the turn before it ends. "wait" says "part of
// it", and is then stopped.
func (n *native) respond(ctx context.Context, opts agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
	n.mu.Lock()
	deaf, record := n.deaf, n.record
	n.mu.Unlock()
	if record == nil {
		record = exchange
	}
	if turn.Text == "wait" {
		n.add(historyUser("", "wait"), historyReply("", "part of"))
		emit(agent.ReplyDelta{ReplyID: "r", Text: "part of it"})
		<-ctx.Done()
		return
	}
	if !deaf {
		n.add(record(turn.Text)...)
	}
	echoes(ctx, opts, turn, emit)
}

// exchange is a turn that echoes, as recorded.
func exchange(text string) []agent.HistoryItem {
	return []agent.HistoryItem{historyUser("", text), historyReply("", "re: "+text)}
}

func (n *native) add(items ...agent.HistoryItem) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offer(append(n.items, items...))
}

func (n *native) set(items ...agent.HistoryItem) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offer(items)
}

func (n *native) offer(items []agent.HistoryItem) {
	n.items = items
	offer(n.b, n.support, readSession(listedSession("a", n.ws.Path, len(items)), slices.Clone(items)...))
}

func markOf(t *testing.T, b *bench, id string) model.HistoryMark {
	t.Helper()
	m, err := workbench.HistoryMark(b.Workbench, id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// marked waits until the session's boundary is at its message last.
func marked(t *testing.T, b *bench, id string, last int) {
	t.Helper()
	for end := time.Now().Add(time.Minute); markOf(t, b, id).LastSeq != last; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("mark = %+v, want it at %d", markOf(t, b, id), last)
		}
	}
}

func checked(t *testing.T, b *bench, id string, want workbench.HistoryCheckOutcome) *workbench.HistoryCheck {
	t.Helper()
	c, err := b.CheckHistory(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Outcome != want {
		t.Fatalf("check = %+v, want %s", c, want)
	}
	return c
}

// held sends a message that is held back, and returns its ID in the outbox.
func held(t *testing.T, b *bench, id, text string, want workbench.HistoryCheckOutcome) string {
	t.Helper()
	var h *workbench.HistoryHeldError
	if err := b.Send(id, text); !errors.As(err, &h) || h.Check.Outcome != want {
		t.Fatalf("Send = %v, want it held for %s", err, want)
	}
	st, out := b.Status(id), b.Outbox(id).Pending
	if st.Running || st.Connected || !errors.As(st.Error, &h) || len(out) != 1 || out[0].State != workbench.PendingFailed || out[0].Message.Text != text {
		t.Fatalf("status = %+v, outbox = %+v", st, out)
	}
	return out[0].ID
}

func sendAgain(t *testing.T, b *bench, id, pending string) error {
	t.Helper()
	done := make(chan error, 1)
	if err := b.RetryPendingAsync(id, pending, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	err := <-done
	b.idle(t, id)
	return err
}

// aibo goes on, then a terminal: only the terminal's turns are added, once.
func TestAppendHistory(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	if err := b.Rename(x.ID, "mine"); err != nil {
		t.Fatal(err)
	}
	target, err := b.NewSession(n.ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := b.ReferenceRange(x.ID, 1, 3, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	checked(t, b, x.ID, workbench.HistoryCurrent)
	b.say(t, x.ID, "here")
	marked(t, b, x.ID, 5)
	checked(t, b, x.ID, workbench.HistoryCurrent)

	n.add(append(exchange("there"), exchange("again")...)...)
	before := markOf(t, b, x.ID)
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	if c.Total != 4 || c.Updated != 0 || c.Head[0].Text != "there" || c.Head[3].Text != "re: again" || !c.Support.Resume {
		t.Errorf("check = %+v", c)
	}
	const history = "ask a||answer a|here|re: here"
	if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != history {
		t.Error("checking changed the session")
	}

	got, err := b.AppendHistory(t.Context(), c)
	if err != nil || got.From != 6 || got.To != 9 || len(got.Kept) != 0 {
		t.Fatalf("appended = %+v, %v", got, err)
	}
	if b.Status(x.ID).Connected {
		t.Error("the native session still runs, without what was added")
	}
	ms := b.messages(t, x.ID)
	if said(ms) != history+"|there|re: there|again|re: again" || ms[8].Seq != 9 {
		t.Errorf("messages = %+v", ms)
	}
	if now, _ := b.Session(x.ID); now.Title != "mine" || !slices.Equal(now.NativeIDs, []string{"a"}) {
		t.Errorf("session = %+v", now)
	}
	if now, ok := b.Reference(ref.ID); !ok || now.From != 1 || now.To != 3 || now.Brief != ref.Brief {
		t.Errorf("reference = %+v", now)
	}

	// Again there is nothing, for a second click either.
	checked(t, b, x.ID, workbench.HistoryCurrent)
	if _, err := b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("appending again: %v", err)
	}
	b.say(t, x.ID, "back")
	marked(t, b, x.ID, 11)
	if starts := b.fake.Starts(); len(starts) != 2 || starts[1].ResumeID != "a" {
		t.Errorf("starts = %+v", starts)
	}
	checked(t, b, x.ID, workbench.HistoryCurrent)
}

// Turns after which the boundary could not move are found by a later check.
func TestCheckHistoryFindsOwnTurns(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.mu.Lock()
	n.deaf = true
	n.mu.Unlock()
	b.say(t, x.ID, "here")
	n.add(append(exchange("here"), exchange("there")...)...)
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	if c.Total != 2 || c.Head[0].Text != "there" {
		t.Errorf("check = %+v", c)
	}
	if m := markOf(t, b, x.ID); m.LastSeq != 5 {
		t.Errorf("mark = %+v", m)
	}

	// One not in the native history is not passed over.
	if _, err := b.AppendHistory(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	b.say(t, x.ID, "lost")
	n.add(exchange("other")...)
	before := markOf(t, b, x.ID)
	if c := checked(t, b, x.ID, workbench.HistoryConflict); !errors.Is(c.Err, workbench.ErrHistoryUnlocated) {
		t.Errorf("err = %v", c.Err)
	}
	if markOf(t, b, x.ID) != before {
		t.Error("the boundary moved")
	}
}

// A reply that was cut off may be recorded otherwise.
func TestCheckHistoryAfterStop(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	if err := b.Send(x.ID, "wait"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the reply", func() bool { return len(b.messages(t, x.ID)) == 5 })
	if err := b.Stop(x.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, x.ID)
	n.add(exchange("there")...)
	if c := checked(t, b, x.ID, workbench.HistoryAdded); c.Total != 2 || c.Head[0].Text != "there" {
		t.Errorf("check = %+v", c)
	}
}

// The record of a reply cut off has more than aibo got: passing over it would
// lose the rest without a word.
func TestCheckHistoryAfterStopWithMore(t *testing.T) {
	for name, after := range map[string][]agent.HistoryItem{"last": nil, "gone on": exchange("there")} {
		t.Run(name, func(t *testing.T) {
			n, x := nativeBench(t, allHistory)
			b := n.b
			before := markOf(t, b, x.ID)
			base := slices.Clone(n.items)
			if err := b.Send(x.ID, "wait"); err != nil {
				t.Fatal(err)
			}
			b.waitFor(t, "the reply", func() bool { return len(b.messages(t, x.ID)) == 5 })
			if err := b.Stop(x.ID); err != nil {
				t.Fatal(err)
			}
			b.idle(t, x.ID)
			n.set(slices.Concat(base, []agent.HistoryItem{historyUser("", "wait"), historyReply("", "part of it, and the rest")}, after)...)
			if c := checked(t, b, x.ID, workbench.HistoryConflict); !errors.Is(c.Err, workbench.ErrHistoryUnlocated) {
				t.Errorf("err = %v", c.Err)
			}
			if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a|wait|part of it" {
				t.Error("the session changed")
			}
		})
	}
}

// Before the native session is resumed, the message waits for the user.
func TestResumeHeldForAdded(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.add(exchange("there")...)
	before := markOf(t, b, x.ID)
	pending := held(t, b, x.ID, "go on", workbench.HistoryAdded)
	if err := sendAgain(t, b, x.ID, pending); err == nil {
		t.Error("sent without the user's word")
	}
	if len(b.fake.Starts()) != 0 || markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" {
		t.Error("holding it back changed the session, or resumed it")
	}

	var h *workbench.HistoryHeldError
	if err := b.Outbox(x.ID).Pending[0].Err; !errors.As(err, &h) {
		t.Fatalf("err = %v", err)
	}
	if err := b.ContinueHistory(h.Check); !errors.Is(err, workbench.ErrHistoryChoice) {
		t.Errorf("going on without what was added: %v", err)
	}
	if _, err := b.AppendHistory(t.Context(), h.Check); err != nil {
		t.Fatal(err)
	}
	if err := b.Status(x.ID).Error; err != nil {
		t.Errorf("still failed: %v", err)
	}
	if err := sendAgain(t, b, x.ID, pending); err != nil {
		t.Fatal(err)
	}
	if got := said(b.messages(t, x.ID)); got != "ask a||answer a|there|re: there|go on|re: go on" || len(b.Outbox(x.ID).Pending) != 0 {
		t.Errorf("messages = %s", got)
	}
	if starts := b.fake.Starts(); len(starts) != 1 || starts[0].ResumeID != "a" {
		t.Errorf("starts = %+v", starts)
	}
}

func TestStopWhileChecking(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	release := b.fake.HoldHistory()
	done := make(chan error, 1)
	if err := b.SendMessageAsync(x.ID, workbench.Outgoing{Text: "no"}, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	asking(t, b.fake, 1)
	if err := b.Stop(x.ID); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-done; !errors.Is(err, workbench.ErrSendCanceled) || len(b.fake.Starts()) != 0 {
		t.Errorf("err = %v, starts = %+v", err, b.fake.Starts())
	}
}

// What is not known to go on from the session is never added to it. The user
// may go on all the same, once, and keep a branch beside it.
func TestHistoryConflicts(t *testing.T) {
	first := func(n *native) []agent.HistoryItem { return slices.Clone(n.items) }
	for name, c := range map[string]struct {
		change func(*native)
		want   error // nil for unreadable
	}{
		"rewritten": {func(n *native) {
			n.set(append(first(n)[:3:3], historyReply("", "other"))...)
		}, workbench.ErrHistoryRewritten},
		"branched": {func(n *native) {
			n.set(append(first(n)[:1:1], append(exchange("else"), exchange("more")...)...)...)
		}, workbench.ErrHistoryRewritten},
		"compacted": {func(n *native) {
			n.set(append([]agent.HistoryItem{{Kind: agent.HistoryCompaction, Text: "summary"}}, append(exchange("one"), exchange("two")...)...)...)
		}, workbench.ErrHistoryRewritten},
		"shortened": {func(n *native) { n.set(first(n)[:3]...) }, workbench.ErrHistoryShortened},
		"gone":      {func(n *native) { offer(n.b, allHistory) }, nil},
		"no longer": {func(n *native) { offer(n.b, agent.HistorySupport{}) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			n, x := nativeBench(t, allHistory)
			b := n.b
			before := markOf(t, b, x.ID)
			c.change(n)
			outcome := workbench.HistoryConflict
			if c.want == nil {
				outcome = workbench.HistoryUnreadable
			}
			got := checked(t, b, x.ID, outcome)
			if got.Err == nil || c.want != nil && !errors.Is(got.Err, c.want) {
				t.Errorf("err = %v", got.Err)
			}
			if _, err := b.AppendHistory(t.Context(), got); !errors.Is(err, workbench.ErrHistoryChoice) {
				t.Errorf("appending: %v", err)
			}

			branch, err := b.SnapshotHistory(t.Context(), got)
			if c.want == nil {
				if !errors.Is(err, workbench.ErrHistoryChoice) {
					t.Errorf("a snapshot of nothing: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if !branch.ReadOnly || len(branch.NativeIDs) != 0 || branch.Import.NativeID != "a" || len(b.messages(t, branch.ID)) != got.Total {
					t.Errorf("snapshot = %+v", branch)
				}
				refusesAll(t, b, branch.ID)
				if _, err := b.CheckHistory(t.Context(), branch.ID); !errors.Is(err, workbench.ErrHistoryUnbound) {
					t.Errorf("checking the snapshot: %v", err)
				}
			}

			pending := held(t, b, x.ID, "go on", outcome)
			if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" || len(b.fake.Starts()) != 0 {
				t.Error("the session changed, or was resumed")
			}
			if err := b.ContinueHistory(got); err != nil {
				t.Fatal(err)
			}
			if err := sendAgain(t, b, x.ID, pending); err != nil {
				t.Fatal(err)
			}
			starts := b.fake.Starts()
			if len(starts) != 1 || starts[0].ResumeID != "a" || said(b.messages(t, x.ID)) != "ask a||answer a|go on|re: go on" {
				t.Errorf("starts = %+v, messages %s", starts, said(b.messages(t, x.ID)))
			}
			// One only unreadable is as before once it can be read again.
			if c.want != nil && markOf(t, b, x.ID) != before {
				t.Error("the boundary moved")
			}
		})
	}
}

// A native session that took over is compared from its own start.
func TestCheckHistoryAfterReset(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.mu.Lock()
	n.deaf = true
	n.mu.Unlock()
	b.fake.FailResumes("lost")
	if err := b.Send(x.ID, "go on"); !errors.Is(err, agent.ErrResumeFailed) {
		t.Fatalf("Send = %v", err)
	}
	if err := b.Recover(x.ID, workbench.Fresh); err != nil {
		t.Fatal(err)
	}
	b.fake.FailResumes("")
	offer(b, allHistory, readSession(listedSession("fake-native-1", n.ws.Path, 1), append(exchange("anew"), exchange("there")...)...))
	b.say(t, x.ID, "anew")
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	if c.NativeID != "fake-native-1" || c.Total != 2 || c.Head[0].Text != "there" {
		t.Errorf("check = %+v", c)
	}
	if got, err := b.AppendHistory(t.Context(), c); err != nil || got.From != 6 || got.To != 7 {
		t.Errorf("appended = %+v, %v", got, err)
	}
	checked(t, b, x.ID, workbench.HistoryCurrent)
}

// Going on in spite of one conflict is not going on in spite of another.
func TestContinueHistoryOnlyAsSeen(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.set(exchange("one")...)
	c := checked(t, b, x.ID, workbench.HistoryConflict)
	if err := b.ContinueHistory(c); err != nil {
		t.Fatal(err)
	}
	n.set(append(exchange("one"), exchange("two")...)...)
	held(t, b, x.ID, "go on", workbench.HistoryConflict)
	if _, err := b.SnapshotHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("a snapshot of what was not seen: %v", err)
	}
	if len(b.fake.Starts()) != 0 {
		t.Error("resumed")
	}
}

// Either side changing between the check and the user's word stops it.
func TestAppendHistoryChecksAgain(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.add(exchange("there")...)
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	before := markOf(t, b, x.ID)
	unchanged := func(what string) {
		t.Helper()
		if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" {
			t.Errorf("%s: the session changed", what)
		}
	}

	release := b.fake.HoldHistory()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := b.AppendHistory(ctx, c); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("canceled: %v", err)
	}
	release()
	unchanged("canceled")

	n.add(exchange("later")...)
	if _, err := b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("grown: %v", err)
	}
	unchanged("grown")

	running := readSession(listedSession("a", n.ws.Path, 1), n.items...)
	running.Result.Session.Activity = agent.HistoryRunning
	offer(b, allHistory, running)
	if _, err := b.CheckHistory(t.Context(), x.ID); !errors.Is(err, workbench.ErrHistoryRunning) {
		t.Errorf("running: %v", err)
	}
	if err := b.Send(x.ID, "go on"); !errors.Is(err, workbench.ErrHistoryRunning) || len(b.fake.Starts()) != 0 {
		t.Errorf("sent while it runs elsewhere: %v", err)
	}
	unchanged("running")
}

// The native session is another version though its messages are the same: the
// user is asked again.
func TestAppendHistoryOfAnotherVersion(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.add(exchange("there")...)
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	before := markOf(t, b, x.ID)
	r := readSession(listedSession("a", n.ws.Path, len(n.items)), n.items...)
	r.Result.Version = "v2"
	offer(b, allHistory, r)
	if _, err := b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("err = %v", err)
	}
	if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" {
		t.Error("the session changed")
	}
	if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); err != nil {
		t.Error(err)
	}
	if m := markOf(t, b, x.ID); m.Version != "v2" || m.LastSeq != 5 {
		t.Errorf("mark = %+v", m)
	}
}

// Appending what is out of date does not move the boundary either, though a
// check would, past a turn of aibo's.
func TestStaleAppendLeavesBoundary(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	b.say(t, x.ID, "here")
	marked(t, b, x.ID, 5)
	base := slices.Clone(n.items)
	n.add(exchange("there")...)
	c := checked(t, b, x.ID, workbench.HistoryAdded)

	// Stopped, so that nothing moves the boundary once it ends.
	if err := b.Send(x.ID, "wait"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "the reply", func() bool { return len(b.messages(t, x.ID)) == 7 })
	if err := b.Stop(x.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, x.ID)
	n.set(slices.Concat(base, []agent.HistoryItem{historyUser("", "wait"), historyReply("", "part of")}, exchange("there"))...)
	before := markOf(t, b, x.ID)
	if _, err := b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("err = %v", err)
	}
	if now := markOf(t, b, x.ID); now != before || now.LastSeq != 5 {
		t.Errorf("mark = %+v, want %+v", now, before)
	}

	c = checked(t, b, x.ID, workbench.HistoryAdded)
	if m := markOf(t, b, x.ID); m.LastSeq != 7 {
		t.Errorf("mark = %+v", m)
	}
	if got, err := b.AppendHistory(t.Context(), c); err != nil || got.From != 8 || got.To != 9 {
		t.Errorf("appended = %+v, %v", got, err)
	}
}

// Canceled once all was read, while the workbench is at something else.
func TestAppendHistoryCanceledAfterReading(t *testing.T) {
	var hold atomic.Bool
	holding, free := make(chan struct{}), make(chan struct{})
	n, x := nativeBench(t, allHistory, func() time.Time {
		if hold.CompareAndSwap(true, false) {
			close(holding)
			<-free
		}
		return time.Now()
	})
	b := n.b
	n.add(exchange("there")...)
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	before := markOf(t, b, x.ID)

	release := b.fake.HoldHistory()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, made := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := b.AppendHistory(ctx, c)
		done <- err
	}()
	asking(t, b.fake, 1)
	// NewSession asks for the time with the workbench locked.
	hold.Store(true)
	go func() {
		_, err := b.NewSession(n.ws.ID, fake.Kind, "")
		made <- err
	}()
	<-holding
	release()
	asking(t, b.fake, 0)
	time.Sleep(20 * time.Millisecond) // until it waits for the lock
	cancel()
	close(free)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if err := <-made; err != nil {
		t.Error(err)
	}
	if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" {
		t.Error("the session changed")
	}
	if _, err := b.AppendHistory(t.Context(), c); err != nil {
		t.Error(err)
	}
}

// Messages and boundary are stored together, or neither.
func TestAppendHistoryNotStored(t *testing.T) {
	for name, trigger := range map[string]string{
		"message":  `BEFORE INSERT ON messages`,
		"boundary": `BEFORE UPDATE ON history_marks`,
	} {
		t.Run(name, func(t *testing.T) {
			n, x := nativeBench(t, allHistory)
			b := n.b
			n.add(exchange("there")...)
			c := checked(t, b, x.ID, workbench.HistoryAdded)
			before := markOf(t, b, x.ID)
			db, err := sql.Open("sqlite", "file:"+filepath.Join(b.dir, store.DBFile)+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`CREATE TRIGGER broken ` + trigger + ` BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
				t.Fatal(err)
			}
			if _, err := b.AppendHistory(t.Context(), c); err == nil || errors.Is(err, workbench.ErrHistoryStale) {
				t.Errorf("err = %v", err)
			}
			if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" {
				t.Error("the session changed")
			}
			if _, err := db.Exec(`DROP TRIGGER broken`); err != nil {
				t.Fatal(err)
			}
			if got, err := b.AppendHistory(t.Context(), c); err != nil || got.From != 4 || got.To != 5 {
				t.Errorf("trying again: %+v, %v", got, err)
			}
			checked(t, b, x.ID, workbench.HistoryCurrent)
		})
	}
}

func TestCheckHistoryOnlyWhenIdle(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	if err := b.Send(x.ID, "wait"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CheckHistory(t.Context(), x.ID); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("err = %v", err)
	}
	b.Stop(x.ID)
	b.idle(t, x.ID)
	own, err := b.NewSession(n.ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.CheckHistory(t.Context(), own.ID); !errors.Is(err, workbench.ErrHistoryUnbound) {
		t.Errorf("err = %v", err)
	}
	if _, err := b.CheckHistory(t.Context(), "none"); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("err = %v", err)
	}
}

func TestAppendHistoryReadOnly(t *testing.T) {
	n, x := nativeBench(t, agent.HistorySupport{Read: true})
	b := n.b
	n.add(exchange("there")...)
	if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); err != nil {
		t.Fatal(err)
	}
	checked(t, b, x.ID, workbench.HistoryCurrent)
	if said(b.messages(t, x.ID)) != "ask a||answer a|there|re: there" {
		t.Errorf("messages = %s", said(b.messages(t, x.ID)))
	}
	refusesAll(t, b, x.ID)
	n.set(exchange("else")...)
	if err := b.ContinueHistory(checked(t, b, x.ID, workbench.HistoryConflict)); !errors.Is(err, workbench.ErrImportedReadOnly) {
		t.Errorf("err = %v", err)
	}
}

// The result of an imported call comes with a turn of aibo's. The boundary does
// not pass it before it is appended; amid the turn there is no place for one.
func TestLateResultWithOwnTurn(t *testing.T) {
	late := historyResult("late", "awake")
	bench := func(t *testing.T, record func(string) []agent.HistoryItem) (*native, model.Session) {
		n, x := nativeBench(t, allHistory)
		n.add(historyUser("", "run"), historyCall("late", "sleep", `{}`))
		if _, err := n.b.AppendHistory(t.Context(), checked(t, n.b, x.ID, workbench.HistoryAdded)); err != nil {
			t.Fatal(err)
		}
		n.mu.Lock()
		n.record = record
		n.mu.Unlock()
		return n, x
	}
	t.Run("after", func(t *testing.T) {
		n, x := bench(t, func(text string) []agent.HistoryItem { return append(exchange(text), late) })
		b := n.b
		b.say(t, x.ID, "here")
		marked(t, b, x.ID, 7)
		for range 2 { // checking does not pass it either
			if c := checked(t, b, x.ID, workbench.HistoryAdded); c.Total != 0 || c.Updated != 1 {
				t.Errorf("check = %+v", c)
			}
		}
		if ms := b.messages(t, x.ID); ms[4].Tool.Done {
			t.Errorf("call = %+v", ms[4].Tool)
		}
		if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); err != nil {
			t.Fatal(err)
		}
		if ms := b.messages(t, x.ID); len(ms) != 7 || !ms[4].Tool.Done || ms[4].Tool.Output != "awake" {
			t.Errorf("messages = %+v", ms)
		}
		checked(t, b, x.ID, workbench.HistoryCurrent)
	})
	t.Run("amid", func(t *testing.T) {
		n, x := bench(t, func(text string) []agent.HistoryItem {
			return []agent.HistoryItem{historyUser("", text), late, historyReply("", "re: "+text)}
		})
		b := n.b
		before := markOf(t, b, x.ID)
		b.say(t, x.ID, "here")
		if c := checked(t, b, x.ID, workbench.HistoryConflict); !errors.Is(c.Err, workbench.ErrHistoryUnlocated) {
			t.Errorf("err = %v", c.Err)
		}
		if markOf(t, b, x.ID) != before {
			t.Error("the boundary moved")
		}
	})
}

// A result that came later is the imported call's, unless a reference shows the
// call; one of a call that was not imported has no place to go.
func TestAppendHistoryLateResults(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	n.add(historyUser("", "run"), historyCall("late", "sleep", `{}`))
	if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); err != nil {
		t.Fatal(err)
	}
	n.add(historyResult("late", "awake"))
	c := checked(t, b, x.ID, workbench.HistoryAdded)
	if c.Total != 0 || c.Updated != 1 {
		t.Errorf("check = %+v", c)
	}
	got, err := b.AppendHistory(t.Context(), c)
	if err != nil || got.From != 0 || got.To != 0 {
		t.Fatalf("appended = %+v, %v", got, err)
	}
	if ms := b.messages(t, x.ID); len(ms) != 5 || ms[4].Tool == nil || ms[4].Tool.Output != "awake" || !ms[4].Tool.Done {
		t.Errorf("messages = %+v", ms)
	}

	n.mu.Lock()
	n.deaf = true
	n.mu.Unlock()
	b.say(t, x.ID, "here")
	n.add(historyUser("", "here"), historyCall("own", "sleep", `{}`), historyReply("", "re: here"))
	checked(t, b, x.ID, workbench.HistoryCurrent)
	n.add(historyResult("own", "awake"))
	before := markOf(t, b, x.ID)
	if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); !errors.Is(err, workbench.ErrHistoryUnlocated) {
		t.Errorf("err = %v", err)
	}
	checked(t, b, x.ID, workbench.HistoryConflict)
	if markOf(t, b, x.ID) != before {
		t.Error("the boundary moved")
	}
}
