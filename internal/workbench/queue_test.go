package workbench_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// queueUp queues messages of only words.
func queueUp(t *testing.T, b *bench, id string, words ...string) {
	t.Helper()
	for _, text := range words {
		if err := b.QueueMessage(id, workbench.Outgoing{Text: text}); err != nil {
			t.Fatal(err)
		}
	}
}

// queueText is the words of the queue, in order.
func queueText(b *bench, id string) string {
	var out []string
	for _, q := range b.Queue(id).Items {
		out = append(out, q.Text)
	}
	return strings.Join(out, "|")
}

func wantQueue(t *testing.T, b *bench, id, words string, paused workbench.QueuePause) {
	t.Helper()
	if got, q := queueText(b, id), b.Queue(id); got != words || q.Paused != paused {
		t.Errorf("queue = %q, paused %q; want %q, %q", got, q.Paused, words, paused)
	}
}

// gotText is the words of the turns the Agent got.
func gotText(sc *script) string {
	turns, _ := sc.received()
	var out []string
	for _, turn := range turns {
		out = append(out, turn.Text)
	}
	return strings.Join(out, "|")
}

// queueing is a session with "one" running and words queued.
func queueing(t *testing.T, words ...string) (*bench, *script, model.Session) {
	t.Helper()
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	t.Cleanup(func() { b.Close() })
	_, s := newSession(t, b)
	if err := b.Send(s.ID, "one"); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 1)
	queueUp(t, b, s.ID, words...)
	return b, sc, s
}

// Each queued message is a turn of its own, in order, begun once the one
// before completed.
func TestQueueGoesOnTurnByTurn(t *testing.T) {
	b, sc, s := queueing(t, "two", "three")
	wantQueue(t, b, s.ID, "two|three", workbench.NotPaused)
	if ms := b.messages(t, s.ID); len(ms) != 1 {
		t.Errorf("queued messages are recorded: %+v", ms)
	}
	sc.endTurn()
	received(t, sc, 2)
	b.waitFor(t, "the queue to shrink", func() bool { return queueText(b, s.ID) == "three" })
	sc.endTurn()
	received(t, sc, 3)
	sc.endTurn()
	b.waitFor(t, "the end", func() bool { return !b.Status(s.ID).Running && len(b.Queue(s.ID).Items) == 0 })
	if got := gotText(sc); got != "one|two|three" {
		t.Errorf("the Agent got %q", got)
	}
	if turns := turnsOf(t, b, s.ID); len(turns) != 3 {
		t.Errorf("turns = %+v", turns)
	}
	// With nothing running or waiting, it goes at once.
	queueUp(t, b, s.ID, "four")
	received(t, sc, 4)
	sc.endTurn()
	b.idle(t, s.ID)
}

// What a queued message carries is the message's alone, and waits across a
// restart, which sends nothing by itself.
func TestQueueKeepsWhatItCarries(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := open(t, dir, sc.respond)
	ws, s := newSession(t, b)
	ref := refTo(t, b, sc, ws, s.ID)
	file := filepath.Join(ws.Path, "a.txt")
	os.WriteFile(file, nil, 0o644)
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	busy, _ := b.NewSession(ws.ID, fake.Kind, "")
	release := b.fake.HoldStarts()
	// Referenced again once the first message is on its way without it.
	if err := b.RemoveDraft(ref.ID); err != nil {
		t.Fatal(err)
	}
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "one"})
	ref, err = b.ReferenceSession(ref.SourceID, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	o := workbench.Outgoing{Text: "two", Mentions: []model.Mention{{Path: file, WorkspaceID: ws.ID}}, Attachments: []model.Attachment{image}}
	if err := b.QueueMessage(s.ID, o); err != nil {
		t.Fatal(err)
	}
	o.Mentions[0].Path = "changed"
	if d := b.Drafts(s.ID); len(d) != 0 {
		t.Errorf("the composer still has %+v", d)
	}
	b.DiscardAttachment(image)
	release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	b.Close()

	sc = newScript()
	b = open(t, dir, sc.respond)
	defer b.Close()
	wantQueue(t, b, s.ID, "two", workbench.PausedRestart)
	if d := b.Drafts(s.ID); len(d) != 0 {
		t.Errorf("the queued reference came back to the composer: %+v", d)
	}
	if q := b.Queue(busy.ID); len(q.Items) != 0 || q.Paused != workbench.NotPaused {
		t.Errorf("another session's queue = %+v", q)
	}
	if b.Status(s.ID).Running || len(b.fake.Starts()) != 0 {
		t.Error("a restart went on by itself")
	}
	if err := b.Send(s.ID, "past it"); !errors.Is(err, workbench.ErrQueueWaiting) {
		t.Errorf("sent past the queue: %v", err)
	}
	if err := b.ResumeQueue(s.ID); err != nil {
		t.Fatal(err)
	}
	turn, _ := received(t, sc, 1)
	if !strings.Contains(turn.Text, ref.ID) || !strings.HasSuffix(turn.Text, "two") || len(turn.Files) != 1 || turn.Files[0].Path != file || len(turn.Images) != 1 {
		t.Errorf("the Agent got %+v", turn)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	ms := b.messages(t, s.ID)
	if m := ms[len(ms)-1]; m.Text != "two" || len(m.Refs) != 1 || m.Refs[0] != ref.ID || len(m.Mentions) != 1 || len(m.Attachments) != 1 {
		t.Errorf("message = %+v", m)
	}
	if r, _ := b.Reference(ref.ID); r.State != model.Delivered {
		t.Errorf("reference = %+v", r)
	}
}

// Only a completed turn lets the queue go on; any other end pauses it with
// the reason, and the user lets it go on.
func TestQueuePausesUnlessCompleted(t *testing.T) {
	for _, tc := range []struct {
		end  agent.TurnEnded
		want workbench.QueuePause
	}{
		{agent.TurnEnded{Reason: agent.EndCanceled, Interrupted: true}, workbench.PausedStopped},
		{agent.TurnEnded{Reason: agent.EndLimited}, workbench.PausedLimited},
		{agent.TurnEnded{Reason: agent.EndRefused}, workbench.PausedRefused},
		{agent.TurnEnded{Reason: agent.EndFailed}, workbench.PausedFailed},
		{agent.TurnEnded{Native: "brand_new"}, workbench.PausedUnknown},
	} {
		b, sc, s := queueing(t, "two")
		b.fake.EndTurnsWith(tc.end)
		sc.endTurn()
		b.idle(t, s.ID)
		wantQueue(t, b, s.ID, "two", tc.want)
		// More goes to its end.
		queueUp(t, b, s.ID, "three")
		wantQueue(t, b, s.ID, "two|three", tc.want)
		if got := gotText(sc); got != "one" {
			t.Errorf("%+v: the Agent got %q", tc.end, got)
		}
		b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndCompleted})
		if err := b.ResumeQueue(s.ID); err != nil {
			t.Fatal(err)
		}
		received(t, sc, 2)
		sc.endTurn()
		received(t, sc, 3)
		sc.endTurn()
		b.idle(t, s.ID)
	}

	// Completed, but with an error in it.
	b, sc, s := queueing(t, "two")
	sc.emit(agent.Failed{Message: "half of it"})
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "two", workbench.PausedFailed)
}

// Paused while a turn runs, the queue waits after it; a pause of the
// user's is not taken for another's.
func TestPauseAndResumeQueue(t *testing.T) {
	b, sc, s := queueing(t, "two")
	b.PauseQueue(s.ID)
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "two", workbench.PausedByUser)
	b.ResumeQueue(s.ID)
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
	b.PauseQueue(s.ID)
	wantQueue(t, b, s.ID, "", workbench.NotPaused)
}

// Stop pauses the queue before it interrupts, whatever the turn makes of
// that.
func TestStopPausesQueue(t *testing.T) {
	b, sc, s := queueing(t, "two")
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "two", workbench.PausedStopped)
	if got := gotText(sc); got != "one" {
		t.Errorf("the Agent got %q", got)
	}
}

// reopened is a session whose queue a previous run left, with no native
// session.
func reopened(t *testing.T, words ...string) (*bench, *script, model.Session) {
	t.Helper()
	b, _, s := queueing(t, words...)
	b.Close()
	sc := newScript()
	next := open(t, b.dir, sc.respond)
	t.Cleanup(func() { next.Close() })
	return next, sc, s
}

// Stopped while the Agent starts for it, or when it cannot start, a queued
// message goes back to the head of the queue.
func TestQueuedMessageComesBack(t *testing.T) {
	b, sc, s := reopened(t, "two", "three")
	release := b.fake.HoldStarts()
	defer release()
	b.ResumeQueue(s.ID)
	b.waitFor(t, "the start", func() bool { return b.Status(s.ID).Running })
	q := b.Queue(s.ID).Items[0]
	if !q.Sending {
		t.Errorf("queue = %+v", b.Queue(s.ID))
	}
	if p := onlyPending(t, b, s.ID, workbench.PendingSending); p.Message.Text != "two" {
		t.Errorf("outbox = %+v", p)
	}
	if err := b.RemoveQueued(s.ID, q.ID, q.Version); !errors.Is(err, workbench.ErrNoSuchQueued) {
		t.Errorf("removed on its way: %v", err)
	}
	b.Stop(s.ID)
	wantQueue(t, b, s.ID, "two|three", workbench.PausedStopped)
	if q := b.Queue(s.ID).Items[0]; q.Sending || len(b.Outbox(s.ID).Pending) != 0 || len(b.messages(t, s.ID)) != 1 {
		t.Errorf("not back: %+v, outbox %+v", q, b.Outbox(s.ID))
	}

	boom := errors.New("boom")
	b.fake.FailStarts(boom)
	release()
	b.ResumeQueue(s.ID)
	b.waitFor(t, "the failure", func() bool { return b.Queue(s.ID).Paused == workbench.PausedItem })
	wantQueue(t, b, s.ID, "two|three", workbench.PausedItem)
	if q := b.Queue(s.ID).Items[0]; !errors.Is(q.Err, boom) || q.Sending {
		t.Errorf("queued = %+v", q)
	}

	b.fake.FailStarts(nil)
	b.ResumeQueue(s.ID)
	received(t, sc, 1)
	sc.endTurn()
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
	if got := gotText(sc); got != "two|three" {
		t.Errorf("the Agent got %q", got)
	}
}

// A message whose sending failed left the queue: letting the queue go on
// does not send it again, only the user's retry does.
func TestUnknownSendIsNotRepeated(t *testing.T) {
	b, sc, s := queueing(t, "two", "three")
	b.fake.FailSends(errors.New("broken pipe"))
	sc.endTurn()
	b.waitFor(t, "the failure", func() bool { return b.Queue(s.ID).Paused == workbench.PausedUnknown })
	wantQueue(t, b, s.ID, "three", workbench.PausedUnknown)
	if ms := b.messages(t, s.ID); len(ms) != 2 || ms[1].Delivery != model.DeliveryUnknown {
		t.Errorf("messages = %+v", ms)
	}
	b.fake.FailSends(nil)
	if err := b.Retry(s.ID); err != nil {
		t.Fatal(err)
	}
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "three", workbench.PausedUnknown)
	b.ResumeQueue(s.ID)
	received(t, sc, 3)
	sc.endTurn()
	b.idle(t, s.ID)
	if got := gotText(sc); got != "one|two|three" {
		t.Errorf("the Agent got %q", got)
	}
}

// Sent again, a message carries its files and images as before.
func TestRetryCarriesEverything(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	ws, s := newSession(t, b)
	touch(t, ws.Path, "a.txt")
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	b.fake.FailSends(agent.Undelivered(errors.New("boom")))
	b.SendMessage(s.ID, workbench.Outgoing{Text: " /tmp is full", Attachments: []model.Attachment{image},
		Mentions: []model.Mention{{Path: filepath.Join(ws.Path, "a.txt"), WorkspaceID: ws.ID}}})
	b.fake.FailSends(nil)
	if err := b.Retry(s.ID); err != nil {
		t.Fatal(err)
	}
	if turn, _ := received(t, sc, 1); len(turn.Files) != 1 || len(turn.Images) != 1 || strings.TrimSpace(turn.Text) != "/tmp is full" {
		t.Errorf("the Agent got %+v", turn)
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// Queued messages are edited, moved and removed as the window last saw
// them; one behind is refused and changes nothing.
func TestChangeQueue(t *testing.T) {
	b, sc, s := queueing(t, "two", "three", "four")
	items := b.Queue(s.ID).Items
	if err := b.EditQueued(s.ID, items[0].ID, items[0].Version, workbench.Outgoing{Text: "TWO"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.EditQueued(s.ID, items[0].ID, items[0].Version, workbench.Outgoing{Text: "stale"}, nil); !errors.Is(err, workbench.ErrQueueChanged) {
		t.Errorf("a stale edit: %v", err)
	}
	if err := b.MoveQueued(s.ID, items[2].ID, items[2].Version, true); err != nil {
		t.Fatal(err)
	}
	wantQueue(t, b, s.ID, "TWO|four|three", workbench.NotPaused)
	for name, err := range map[string]error{
		"move":   b.MoveQueued(s.ID, items[2].ID, items[2].Version, true),
		"remove": b.RemoveQueued(s.ID, items[1].ID, items[1].Version),
	} {
		if !errors.Is(err, workbench.ErrQueueChanged) {
			t.Errorf("a stale %s: %v", name, err)
		}
	}
	first := b.Queue(s.ID).Items[0]
	if err := b.MoveQueued(s.ID, first.ID, first.Version, true); err != nil || b.Queue(s.ID).Items[0].Version != first.Version {
		t.Errorf("moving the first up: %v", err)
	}
	if err := b.EditQueued(s.ID, first.ID, first.Version, workbench.Outgoing{Text: "  "}, nil); !errors.Is(err, workbench.ErrEmptyMessage) {
		t.Errorf("emptied: %v", err)
	}
	if err := b.EditQueued(s.ID, first.ID, first.Version, workbench.Outgoing{Text: "a", Mentions: []model.Mention{{Path: filepath.Join(t.TempDir(), "x")}}}, nil); !errors.Is(err, workbench.ErrNotReadable) {
		t.Errorf("a file elsewhere: %v", err)
	}
	if err := b.RemoveQueued(s.ID, first.ID, first.Version); err != nil {
		t.Fatal(err)
	}
	if err := b.RemoveQueued(s.ID, first.ID, first.Version); !errors.Is(err, workbench.ErrNoSuchQueued) {
		t.Errorf("removed twice: %v", err)
	}

	old := b.Queue(s.ID).Revision
	queueUp(t, b, s.ID, "five")
	if err := b.ClearQueue(s.ID, old); !errors.Is(err, workbench.ErrQueueChanged) {
		t.Errorf("cleared more than confirmed: %v", err)
	}
	if err := b.ClearQueue(s.ID, b.Queue(s.ID).Revision); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "", workbench.NotPaused)
	if got := gotText(sc); got != "one" {
		t.Errorf("the Agent got %q", got)
	}
}

// Images and references go with the queued message that carried them, when
// edited out of it or removed with it.
func TestQueueFreesWhatItCarried(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	ws, s := newSession(t, b)
	other, _ := b.NewSession(ws.ID, fake.Kind, "")
	converse(t, b, sc, other.ID, "x", "y")
	b.Send(s.ID, "one")
	carry := func() (workbench.QueuedMessage, string) {
		t.Helper()
		r, err := b.ReferenceSession(other.ID, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
		if err != nil {
			t.Fatal(err)
		}
		if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "two", Attachments: []model.Attachment{image}}); err != nil {
			t.Fatal(err)
		}
		q := b.Queue(s.ID).Items[0]
		if len(q.Refs) != 1 || q.Refs[0] != r.ID {
			t.Errorf("queued = %+v", q)
		}
		return q, b.AttachmentPath(image)
	}
	gone := func(what string, q workbench.QueuedMessage, path string) {
		t.Helper()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: the image stayed", what)
		}
		if _, ok := b.Reference(q.Refs[0]); ok || len(b.Drafts(s.ID)) != 0 {
			t.Errorf("%s: the reference stayed", what)
		}
	}
	q, path := carry()
	if err := b.EditQueued(s.ID, q.ID, q.Version, workbench.Outgoing{Text: "two"}, nil); err != nil {
		t.Fatal(err)
	}
	gone("edited", q, path)
	b.RemoveQueued(s.ID, q.ID, q.Version+1)
	q, path = carry()
	b.RemoveQueued(s.ID, q.ID, q.Version)
	gone("removed", q, path)
	sc.endTurn()
	b.idle(t, s.ID)
}

// The first message waits while a window edits it, and goes as edited.
func TestEditingHoldsTheQueue(t *testing.T) {
	b, sc, s := queueing(t, "two", "three")
	q := b.Queue(s.ID).Items[0]
	b.EditingQueued("w1", s.ID, q.ID)
	b.EditingQueued("w2", s.ID, q.ID)
	sc.endTurn()
	b.idle(t, s.ID)
	if q := b.Queue(s.ID).Items[0]; !q.Editing || q.Sending {
		t.Errorf("queued = %+v", q)
	}
	if err := b.EditQueued(s.ID, q.ID, q.Version, workbench.Outgoing{Text: "TWO"}, nil); err != nil {
		t.Fatal(err)
	}
	b.EditingQueued("w1", "", "")
	if b.Status(s.ID).Running {
		t.Error("sent while the other window edits it")
	}
	b.EditingQueued("w2", "", "")
	received(t, sc, 2)
	sc.endTurn()
	received(t, sc, 3)
	sc.endTurn()
	b.idle(t, s.ID)
	if got := gotText(sc); got != "one|TWO|three" {
		t.Errorf("the Agent got %q", got)
	}
}

// Commands are not queued, by name or in words; one that resets the
// context is refused while messages wait for it.
func TestCommandsAreNotQueued(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	s := withCommands(t, b, reviewCmd, clearCmd)
	b.Send(s.ID, "one")
	for _, o := range []workbench.Outgoing{{Command: "review"}, {Text: "/review src"}, {Command: "clear"}} {
		if err := b.QueueMessage(s.ID, o); !errors.Is(err, workbench.ErrCommandNotQueued) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	slashReason(t, b.QueueMessage(s.ID, workbench.Outgoing{Text: "/nothing"}))
	queueUp(t, b, s.ID, " /review as words")
	if q := b.Queue(s.ID).Items[0]; !errors.Is(b.EditQueued(s.ID, q.ID, q.Version, workbench.Outgoing{Text: "/review"}, nil), workbench.ErrCommandNotQueued) {
		t.Error("edited into a command")
	}
	b.PauseQueue(s.ID)
	sc.endTurn()
	b.idle(t, s.ID)
	if err := invoke(b, s.ID, "clear", ""); !errors.Is(err, workbench.ErrQueueReset) {
		t.Errorf("reset with a queue: %v", err)
	}
	// Any other command may go before the queue.
	converseCommand(t, b, sc, s.ID, "review")
	if q := b.Queue(s.ID); len(q.Items) != 1 || q.Paused != workbench.PausedByUser {
		t.Errorf("queue = %+v", q)
	}
	b.ClearQueue(s.ID, b.Queue(s.ID).Revision)
	converseCommand(t, b, sc, s.ID, "clear")
}

// The queue waits for the user once the Agent's context is not the one it
// was written for, or the Agent itself is another.
func TestQueuePausesForAnotherContext(t *testing.T) {
	b, sc, s := reopened(t, "two")
	b.fake.FailResumes("lost")
	b.ResumeQueue(s.ID)
	b.waitFor(t, "the failed resume", func() bool { return b.Status(s.ID).ResumeFailed != nil })
	if err := b.ResumeQueue(s.ID); !errors.Is(err, workbench.ErrNeedsRecovery) {
		t.Errorf("went on without a native session: %v", err)
	}
	// A new native session needs the queue cleared; refused, nothing changes.
	for _, r := range []workbench.Recovery{workbench.Fresh, workbench.FreshWithReference} {
		if err := b.Recover(s.ID, r); !errors.Is(err, workbench.ErrQueueReset) {
			t.Errorf("recovered (%d) with a queue: %v", r, err)
		}
	}
	wantQueue(t, b, s.ID, "two", workbench.PausedItem)
	if x, _ := b.Session(s.ID); x.NativeID() == "" || b.Status(s.ID).ResumeFailed == nil || len(b.Markers(s.ID)) != 0 || len(b.Drafts(s.ID)) != 0 {
		t.Errorf("the refused recovery changed the session: %+v", x)
	}
	if err := b.Recover(s.ID, workbench.Later); err != nil {
		t.Errorf("leaving it for now: %v", err)
	}
	if err := b.ClearQueue(s.ID, b.Queue(s.ID).Revision); err != nil {
		t.Fatal(err)
	}
	if err := b.Recover(s.ID, workbench.Fresh); err != nil {
		t.Fatal(err)
	}
	if x, _ := b.Session(s.ID); x.NativeID() != "" || b.Status(s.ID).ResumeFailed != nil || gotText(sc) != "" {
		t.Errorf("not recovered: %+v, the Agent got %q", x, gotText(sc))
	}

	b, sc, s = queueing(t, "two")
	sc.emit(agent.ContextReset{})
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "two", workbench.PausedReset)

	b, sc, s = queueing(t, "two")
	b.RegisterAgent(fake.New(newScript().respond))
	sc.endTurn()
	b.idle(t, s.ID)
	wantQueue(t, b, s.ID, "two", workbench.PausedAgent)
}

// An image the Agent does not take keeps its message in the queue, not
// recorded, whether that shows only once the Agent started or is known
// already; without the image it goes. Known, no other is queued with one.
func TestQueueWithoutImageSupport(t *testing.T) {
	b, _, s := queueing(t)
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	o := workbench.Outgoing{Text: "two", Attachments: []model.Attachment{image}}
	if err := b.QueueMessage(s.ID, o); err != nil {
		t.Fatal(err)
	}
	queueUp(t, b, s.ID, "three")
	b.Close()

	sc := newScript()
	b = open(t, b.dir, sc.respond)
	defer b.Close()
	b.fake.RefuseImages(true)
	before := len(b.messages(t, s.ID))
	turns := len(turnsOf(t, b, s.ID))
	for _, known := range []bool{false, true} {
		if got := b.Status(s.ID).Connected; got != known {
			t.Fatalf("connected = %v", got)
		}
		if err := b.ResumeQueue(s.ID); err != nil {
			t.Fatal(err)
		}
		b.waitFor(t, "the pause", func() bool { return b.Queue(s.ID).Paused == workbench.PausedItem })
		wantQueue(t, b, s.ID, "two|three", workbench.PausedItem)
		q := b.Queue(s.ID).Items[0]
		if !errors.Is(q.Err, agent.ErrImagesUnsupported) || q.Sending || len(q.Attachments) != 1 {
			t.Errorf("known %v: queued = %+v", known, q)
		}
		if n := len(b.messages(t, s.ID)); n != before || len(turnsOf(t, b, s.ID)) != turns || len(b.Outbox(s.ID).Pending) != 0 || b.Status(s.ID).Running {
			t.Errorf("known %v: the message was recorded, or is on its way", known)
		}
	}
	if _, err := os.Stat(b.AttachmentPath(image)); err != nil {
		t.Errorf("the image is gone: %v", err)
	}

	other, err := b.AttachImage(s.ID, "y.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "four", Attachments: []model.Attachment{other}}); !errors.Is(err, agent.ErrImagesUnsupported) {
		t.Errorf("queued an image known not to be taken: %v", err)
	}
	wantQueue(t, b, s.ID, "two|three", workbench.PausedItem)

	q := b.Queue(s.ID).Items[0]
	if err := b.EditQueued(s.ID, q.ID, q.Version, workbench.Outgoing{Text: "two"}, nil); err != nil {
		t.Fatal(err)
	}
	b.ResumeQueue(s.ID)
	received(t, sc, 1)
	sc.endTurn()
	received(t, sc, 2)
	sc.endTurn()
	b.idle(t, s.ID)
	if got := gotText(sc); got != "two|three" {
		t.Errorf("the Agent got %q", got)
	}
}

// Windows that all queue, let go on, pause and send at once send every
// message once, a turn each, in the order of each window; turns that end
// before Send returns are no exception.
func TestQueueSendsOnce(t *testing.T) {
	var mu sync.Mutex
	var got []string
	b := open(t, t.TempDir(), func(_ context.Context, _ agent.StartOptions, turn agent.Turn, _ func(agent.Event)) {
		mu.Lock()
		got = append(got, turn.Text)
		mu.Unlock()
	})
	defer b.Close()
	_, s := newSession(t, b)
	const windows, each = 6, 15
	var wg sync.WaitGroup
	for i := range windows {
		wg.Go(func() {
			for n := range each {
				if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: fmt.Sprintf("%d-%02d", i, n)}); err != nil {
					t.Error(err)
				}
				if n%5 == i%5 {
					b.PauseQueue(s.ID)
				}
				b.ResumeQueue(s.ID)
			}
		})
	}
	wg.Wait()
	b.ResumeQueue(s.ID)
	b.waitFor(t, "the queue to empty", func() bool { return !b.Status(s.ID).Running && len(b.Queue(s.ID).Items) == 0 })
	mu.Lock()
	defer mu.Unlock()
	if len(got) != windows*each {
		t.Fatalf("the Agent got %d messages, not %d: %q", len(got), windows*each, got)
	}
	for i := range windows {
		var mine []string
		for _, text := range got {
			if strings.HasPrefix(text, fmt.Sprintf("%d-", i)) {
				mine = append(mine, text)
			}
		}
		if len(mine) != each || !slices.IsSorted(mine) || len(slices.Compact(mine)) != each {
			t.Errorf("window %d: %q", i, mine)
		}
	}
	if turns := turnsOf(t, b, s.ID); len(turns) != windows*each {
		t.Errorf("%d turns", len(turns))
	}
}
