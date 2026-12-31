package workbench_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// sendHeld sends a message without waiting for its Agent, and returns
// where the outcome comes.
func sendHeld(t *testing.T, b *bench, id string, o workbench.Outgoing) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	if err := b.SendMessageAsync(id, o, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	return done
}

// retryHeld is sendHeld for a message of the outbox.
func retryHeld(t *testing.T, b *bench, id, pendingID string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	if err := b.RetryPendingAsync(id, pendingID, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	return done
}

// onlyPending is the one message of the outbox, in state.
func onlyPending(t *testing.T, b *bench, id string, state workbench.PendingState) workbench.PendingMessage {
	t.Helper()
	box := b.Outbox(id)
	if len(box.Pending) != 1 || box.Pending[0].State != state {
		t.Fatalf("outbox = %+v, want one message in state %d", box, state)
	}
	return box.Pending[0]
}

func texts(ms []model.Message) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Text)
	}
	return strings.Join(out, "|")
}

// refTo makes a session with something said in it, referenced in the
// composer of id.
func refTo(t *testing.T, b *bench, sc *script, ws model.Workspace, id string) model.Reference {
	t.Helper()
	src, _ := b.NewSession(ws.ID, fake.Kind, "")
	converse(t, b, sc, src.ID, "来源", "内容")
	r, err := b.ReferenceSession(src.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// While the Agent starts, the message is in the outbox with all it
// carries; what the composer gets meanwhile is the next message's.
func TestPendingKeepsWhatWasSent(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	ws, s := newSession(t, b)
	first := refTo(t, b, sc, ws, s.ID)
	file := filepath.Join(ws.Path, "a.txt")
	os.WriteFile(file, nil, 0o644)
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	release := b.fake.HoldStarts()
	defer release()

	o := workbench.Outgoing{Text: " 第一条 ", Mentions: []model.Mention{{Path: file, WorkspaceID: ws.ID}}, Attachments: []model.Attachment{image}}
	done := sendHeld(t, b, s.ID, o)
	o.Mentions[0].Path, o.Attachments[0].File = "changed", "changed"
	p := onlyPending(t, b, s.ID, workbench.PendingSending)
	if m := p.Message; m.Seq != 0 || m.Text != "第一条" || len(m.Refs) != 1 || m.Refs[0] != first.ID || m.Mentions[0].Path != file || m.Attachments[0].File != image.File {
		t.Errorf("pending = %+v", m)
	}
	if st := b.Status(s.ID); !st.Running || st.Connecting != workbench.Starting {
		t.Errorf("status = %+v", st)
	}
	if d := b.Drafts(s.ID); len(d) != 0 {
		t.Errorf("the composer still has %+v", d)
	}
	if err := b.RemoveDraft(first.ID); !errors.Is(err, workbench.ErrNoSuchReference) {
		t.Errorf("removing a reference on its way: %v", err)
	}
	if err := b.DiscardAttachment(image); err != nil {
		t.Fatal(err)
	}
	src, _ := b.Reference(first.ID)
	second, err := b.ReferenceSession(src.SourceID, s.ID)
	if err != nil {
		t.Fatal(err)
	}

	release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	box := b.Outbox(s.ID)
	if len(box.Pending) != 0 || box.Last != (workbench.Recorded{ID: p.ID, Seq: 1}) {
		t.Errorf("outbox = %+v", box)
	}
	if st := b.Status(s.ID); !st.Running || st.Connecting != workbench.NotConnecting {
		t.Errorf("status = %+v", st)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	ms := b.messages(t, s.ID)
	if len(ms) != 1 || len(ms[0].Refs) != 1 || ms[0].Refs[0] != first.ID {
		t.Errorf("messages = %+v", ms)
	}
	turn, _ := lastTurn(sc)
	if !strings.Contains(turn.Text, first.ID) || strings.Contains(turn.Text, second.ID) || len(turn.Files) != 1 || len(turn.Images) != 1 {
		t.Errorf("the Agent got %+v", turn)
	}
	if d := b.Drafts(s.ID); len(d) != 1 || d[0].ID != second.ID {
		t.Errorf("drafts = %+v", d)
	}

	// Connected already, there is no start to tell of.
	if err := b.Send(s.ID, "又一条"); err != nil {
		t.Fatal(err)
	}
	if st := b.Status(s.ID); st.Connecting != workbench.NotConnecting {
		t.Errorf("status = %+v", st)
	}
	sc.endTurn()
	b.idle(t, s.ID)
}

// Stopped while the Agent starts, a message is canceled at once: nothing
// is recorded, delivered or sent when the start comes through, and only
// its retry goes.
func TestCancelWhileStartingThenRetry(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	ws, s := newSession(t, b)
	r := refTo(t, b, sc, ws, s.ID)
	before, _ := sc.received()
	starts := len(b.fake.Starts())
	release := b.fake.HoldStarts()
	defer release()

	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "你好"})
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	p := onlyPending(t, b, s.ID, workbench.PendingCanceled)
	if st := b.Status(s.ID); st.Running || st.Error != nil || st.Connecting != workbench.NotConnecting {
		t.Errorf("status = %+v", st)
	}
	if got, _ := b.Reference(r.ID); got.State != model.Draft {
		t.Errorf("reference = %+v", got)
	}

	again := retryHeld(t, b, s.ID, p.ID)
	if err := b.RetryPendingAsync(s.ID, p.ID, nil); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("retrying twice: %v", err)
	}
	if q := onlyPending(t, b, s.ID, workbench.PendingSending); q.ID != p.ID {
		t.Errorf("the retry is %q, not %q", q.ID, p.ID)
	}
	release()
	var failed *workbench.DeliveryError
	if err := result(t, done); !errors.Is(err, workbench.ErrSendCanceled) || !errors.As(err, &failed) || failed.Seq != 0 {
		t.Errorf("the canceled send: %v", err)
	}
	if err := result(t, again); err != nil {
		t.Fatal(err)
	}
	if st := b.Status(s.ID); !st.Running || st.Error != nil {
		t.Errorf("status = %+v", st)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if ms := b.messages(t, s.ID); len(ms) != 1 || ms[0].Text != "你好" || len(ms[0].Refs) != 1 {
		t.Errorf("messages = %+v", ms)
	}
	if turns, _ := sc.received(); len(turns) != len(before)+1 {
		t.Errorf("%d turns sent", len(turns)-len(before))
	}
	if n := len(b.fake.Starts()) - starts; n != 1 {
		t.Errorf("%d starts", n)
	}
}

// A canceled message stays canceled when its start fails later: the
// failure says nothing in the session.
func TestCancelThenTheStartFails(t *testing.T) {
	b := openWith(t, t.TempDir(), newScript().respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldStarts()
	defer release()
	b.fake.FailStarts(errors.New("boom"))
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "你好"})
	b.Stop(s.ID)
	release()
	if err := result(t, done); err == nil {
		t.Error("the canceled send went")
	}
	onlyPending(t, b, s.ID, workbench.PendingCanceled)
	if st := b.Status(s.ID); st.Error != nil || st.Running {
		t.Errorf("status = %+v", st)
	}
}

// What the user changed after canceling holds for the start under way.
func TestCancelThenChangeTheModel(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldStarts()
	defer release()
	sendHeld(t, b, s.ID, workbench.Outgoing{Text: "你好"})
	// Starting tells of no change.
	for deadline := time.Now().Add(time.Minute); len(b.fake.Starts()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the Agent never started")
		}
	}
	b.Stop(s.ID)
	p := onlyPending(t, b, s.ID, workbench.PendingCanceled).ID
	if err := b.SetModel(s.ID, "other", ""); err != nil {
		t.Fatal(err)
	}
	again := retryHeld(t, b, s.ID, p)
	release()
	if err := result(t, again); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if _, opts := lastTurn(sc); opts.Model != "other" {
		t.Errorf("ran on %q", opts.Model)
	}
}

// A message that did not go leaves the session's earlier ones alone, and
// its retry sends itself, not the last one recorded.
func TestFailedStartKeepsTheMessageApart(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := openWith(t, dir, sc.respond, workbench.Options{})
	ws, s := newSession(t, b)
	converse(t, b, sc, s.ID, "上一轮", "好")
	b.Close()

	sc = newScript()
	b = openWith(t, dir, sc.respond, workbench.Options{})
	defer b.Close()
	b.spendNativeID(t) // s has it
	r := refTo(t, b, sc, ws, s.ID)
	b.fake.FailStarts(errors.New("boom"))
	release := b.fake.HoldStarts()
	defer release()
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "这一轮"})
	if st := b.Status(s.ID); st.Connecting != workbench.Resuming {
		t.Errorf("status = %+v", st)
	}
	release()
	var failed *workbench.DeliveryError
	if err := result(t, done); !errors.As(err, &failed) || failed.Seq != 0 {
		t.Errorf("the send: %v", err)
	}
	p := onlyPending(t, b, s.ID, workbench.PendingFailed)
	if p.Err == nil || p.Err.Error() != "boom" {
		t.Errorf("reason = %v", p.Err)
	}
	if got := texts(b.messages(t, s.ID)); got != "上一轮|好" {
		t.Errorf("messages = %s", got)
	}

	// It fails again in the same place, for a reason of its own.
	b.fake.FailStarts(errors.New("bang"))
	result(t, retryHeld(t, b, s.ID, p.ID))
	if q := onlyPending(t, b, s.ID, workbench.PendingFailed); q.ID != p.ID || q.Err.Error() != "bang" {
		t.Errorf("pending = %+v", q)
	}
	b.fake.FailStarts(nil)
	if err := result(t, retryHeld(t, b, s.ID, p.ID)); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if got := texts(b.messages(t, s.ID)); got != "上一轮|好|这一轮" {
		t.Errorf("messages = %s", got)
	}
	if turn, _ := lastTurn(sc); !strings.HasSuffix(turn.Text, "这一轮") || !strings.Contains(turn.Text, r.ID) {
		t.Errorf("the Agent got %q", turn.Text)
	}
}

// A reference that cannot be delivered undoes the message: nothing is
// recorded, and the Agent gets nothing.
func TestUndeliverableReferenceRecordsNothing(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	ws, s := newSession(t, b)
	refTo(t, b, sc, ws, s.ID)
	lost := refTo(t, b, sc, ws, s.ID)
	if err := workbench.LoseDraft(b.Workbench, lost.ID); err != nil {
		t.Fatal(err)
	}
	before, _ := sc.received()
	var failed *workbench.DeliveryError
	if err := b.Send(s.ID, "你好"); !errors.As(err, &failed) || failed.Seq != 0 {
		t.Errorf("send: %v", err)
	}
	onlyPending(t, b, s.ID, workbench.PendingFailed)
	if ms := b.messages(t, s.ID); len(ms) != 0 {
		t.Errorf("messages = %+v", ms)
	}
	if turns, _ := sc.received(); len(turns) != len(before) || b.Status(s.ID).Running || b.Received(s.ID) != 0 {
		t.Errorf("sent %d turns, %d references delivered", len(turns)-len(before), b.Received(s.ID))
	}
}

// Once recorded, a message whose sending fails stays, and is not sent
// again by itself, nor offered to be.
func TestFailedSendKeepsTheRecordedMessage(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	b.fake.FailSends(errors.New("broken pipe"))
	var failed *workbench.DeliveryError
	if err := b.Send(s.ID, "你好"); !errors.As(err, &failed) || failed.Seq != 1 {
		t.Fatalf("send: %v", err)
	}
	var why *workbench.Failure
	if st := b.Status(s.ID); st.Running || !errors.As(st.Error, &why) || why.Step != workbench.StepSend {
		t.Errorf("status = %+v", st)
	}
	if got := texts(b.messages(t, s.ID)); got != "你好" || len(b.Outbox(s.ID).Pending) != 0 {
		t.Errorf("messages = %s, outbox = %+v", got, b.Outbox(s.ID))
	}
	if turns, _ := sc.received(); len(turns) != 0 {
		t.Errorf("turns = %+v", turns)
	}
}

// Stopped once recorded, though before the Agent took it, the message is
// a turn's that was stopped.
func TestStopWhileHandingOver(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldSends()
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "你好"})
	b.waitFor(t, "the record", func() bool { return len(b.messages(t, s.ID)) == 1 })
	if err := b.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	if len(b.Outbox(s.ID).Pending) != 0 {
		t.Error("a recorded message was canceled")
	}
	release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	if ends := b.TurnEnds(s.ID); len(ends) != 1 || !ends[0].Stopped {
		t.Errorf("turn ends = %+v", ends)
	}
}

// Messages that did not go are apart from one another: one is sent again
// while another is taken back, whole. None outlives the workbench.
func TestTakeBackAndRestart(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := openWith(t, dir, sc.respond, workbench.Options{})
	ws, s := newSession(t, b)
	one := refTo(t, b, sc, ws, s.ID)
	b.fake.FailStarts(errors.New("boom"))
	b.Send(s.ID, " 一 ")
	file := filepath.Join(ws.Path, "a.txt")
	b.SendMessage(s.ID, workbench.Outgoing{Command: "review", Text: "二", Mentions: []model.Mention{{Path: file, WorkspaceID: ws.ID}}})
	box := b.Outbox(s.ID)
	if len(box.Pending) != 2 || len(box.Pending[1].Message.Refs) != 0 {
		t.Fatalf("outbox = %+v", box)
	}
	// The composer has a reference: nothing is taken back over it.
	draft, _ := b.ReferenceSession(one.SourceID, s.ID)
	if _, err := b.TakeBack(s.ID, box.Pending[0].ID); !errors.Is(err, workbench.ErrDraftInUse) {
		t.Errorf("taking back over a draft: %v", err)
	}
	b.RemoveDraft(draft.ID)
	o, err := b.TakeBack(s.ID, box.Pending[0].ID)
	if err != nil || o.Text != " 一 " {
		t.Errorf("took back %+v, %v", o, err)
	}
	if d := b.Drafts(s.ID); len(d) != 1 || d[0].ID != one.ID {
		t.Errorf("drafts = %+v", d)
	}
	if _, err := b.TakeBack(s.ID, box.Pending[0].ID); !errors.Is(err, workbench.ErrNoSuchPending) {
		t.Errorf("taking back twice: %v", err)
	}
	b.fake.FailStarts(nil)
	if err := result(t, retryHeld(t, b, s.ID, box.Pending[1].ID)); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if turn, _ := lastTurn(sc); turn.Command == nil || turn.Command.Name != "review" || turn.Text != "二" || len(turn.Files) != 1 {
		t.Errorf("the Agent got %+v", turn)
	}
	if d := b.Drafts(s.ID); len(d) != 1 {
		t.Errorf("the retry took the composer's references: %+v", d)
	}
	b.Close()

	// With a message not sent, the workbench closes: its reference is the
	// composer's again, and nothing else is left.
	b = openWith(t, dir, sc.respond, workbench.Options{})
	b.fake.FailStarts(errors.New("boom"))
	b.Send(s.ID, "三")
	onlyPending(t, b, s.ID, workbench.PendingFailed)
	b.Close()
	b = openWith(t, dir, sc.respond, workbench.Options{})
	defer b.Close()
	if box := b.Outbox(s.ID); len(box.Pending) != 0 || len(b.fake.Starts()) != 0 {
		t.Errorf("outbox after a restart = %+v", box)
	}
	if d := b.Drafts(s.ID); len(d) != 1 || d[0].ID != one.ID {
		t.Errorf("drafts after a restart = %+v", d)
	}
}

// A retry checks the message anew: what it lacks by then is why it did
// not go.
func TestRetryChecksAgain(t *testing.T) {
	var ready error
	b := openWith(t, t.TempDir(), newScript().respond, workbench.Options{Ready: func(agent.Kind) error { return ready }})
	defer b.Close()
	_, s := newSession(t, b)
	image, err := b.AttachImage(s.ID, "x.png", pngOf(t, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	b.fake.FailStarts(errors.New("boom"))
	b.SendMessage(s.ID, workbench.Outgoing{Attachments: []model.Attachment{image}})
	p := onlyPending(t, b, s.ID, workbench.PendingFailed)
	fails := func(want error) {
		t.Helper()
		if err := b.RetryPendingAsync(s.ID, p.ID, nil); !errors.Is(err, want) {
			t.Errorf("retry: %v, want %v", err, want)
		}
		if q := onlyPending(t, b, s.ID, workbench.PendingFailed); !errors.Is(q.Err, want) || b.Status(s.ID).Running {
			t.Errorf("pending = %+v", q)
		}
	}
	ready = errors.New("signed out")
	fails(ready)
	ready = nil
	os.Remove(b.AttachmentPath(image))
	fails(workbench.ErrAttachmentGone)

	// A command the Agent no longer tells.
	b.TakeBack(s.ID, p.ID)
	b.SendMessage(s.ID, workbench.Outgoing{Command: "gone"})
	p = onlyPending(t, b, s.ID, workbench.PendingFailed)
	b.fake.SetCommands([]agent.Command{{Name: "review"}}, false)
	b.CommandList(s.ID, src, workbench.LoadCommands)
	b.waitCommands(t, s.ID)
	fails(workbench.ErrSlashCommand)
}

// Deleting a session whose Agent starts lets its message go with it.
func TestDeleteWhileStarting(t *testing.T) {
	b := openWith(t, t.TempDir(), newScript().respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldStarts()
	defer release()
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "你好"})
	if err := b.DeleteSession(s.ID); err != nil {
		t.Fatal(err)
	}
	release()
	if err := result(t, done); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("the send: %v", err)
	}
	if box := b.Outbox(s.ID); len(box.Pending) != 0 {
		t.Errorf("outbox = %+v", box)
	}
}
