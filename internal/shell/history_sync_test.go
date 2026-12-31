package shell_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// newSyncWindow is a window on a session imported from "a", three messages
// long, whose Agent answers at once.
func newSyncWindow(t *testing.T, support agent.HistorySupport) *importWindow {
	t.Helper()
	f := fake.New(func(_ context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		emit(agent.ReplyDone{ReplyID: "r", Text: "re: " + turn.Text})
	})
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, err := wb.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sh := shell.New(wb, shell.Options{})
	x := &importWindow{slowStart: &slowStart{t: t, f: f, wb: wb, release: func() {}}, sh: sh, ws: ws}
	x.tt = ui.NewTester(sh.View, 1500, 1400)
	x.frame()
	f.SetHistory(history(support, x.native("a")))
	x.from(fakeName)
	x.review(1, "a")
	x.click(locales.ImportStart(1))
	x.until("the session", func() bool { return !x.dialogOpen() && len(wb.Sessions()) == 1 })
	x.id = wb.Sessions()[0].ID
	x.frame()
	return x
}

// grow has a terminal go on in the native session.
func (x *importWindow) grow(support agent.HistorySupport) {
	x.f.SetHistory(history(support, x.native("a",
		agent.HistoryItem{Kind: agent.HistoryUser, Text: "asked there"},
		agent.HistoryItem{Kind: agent.HistoryReply, Text: "answered there"})))
}

// rewrite changes what was imported already.
func (x *importWindow) rewrite(support agent.HistorySupport) {
	r := x.native("a")
	r.Batches[0][3].Text = "another answer"
	x.f.SetHistory(history(support, r))
}

// hold sends a message, which is held back, and opens the dialog.
func (x *importWindow) hold(words string) {
	x.t.Helper()
	x.send(words)
	x.until("the banner", func() bool { return x.tt.HasText(locales.SyncReview()) && !x.wb.Status(x.id).Running })
	x.stillHeld()
	x.click(locales.SyncReview())
	x.shows(locales.SyncWaiting(words))
}

func (x *importWindow) stillHeld() {
	x.t.Helper()
	if n := len(x.wb.Outbox(x.id).Pending); n != 1 || len(x.f.Starts()) != 0 {
		x.t.Fatalf("%d messages wait, %d native sessions started", n, len(x.f.Starts()))
	}
}

// said are the texts of the session's user messages.
func (x *importWindow) said() []string {
	x.t.Helper()
	ms, err := x.wb.Messages(x.id)
	if err != nil {
		x.t.Fatal(err)
	}
	var out []string
	for _, m := range ms {
		if m.Kind == model.UserMessage {
			out = append(out, m.Text)
		}
	}
	return out
}

// answered waits for the turn of words, and checks what was said until then
// and that the native session was resumed once.
func (x *importWindow) answered(words string, want ...string) {
	x.t.Helper()
	x.until("the reply", func() bool { return hasTextLike(x.tt, "re: "+words) && !x.wb.Status(x.id).Running })
	if got := x.said(); !slices.Equal(got, want) {
		x.t.Errorf("said %q, want %q", got, want)
	}
	if starts := x.f.Starts(); len(starts) != 1 || starts[0].ResumeID != "a" {
		x.t.Errorf("starts = %+v", starts)
	}
	if n := len(x.wb.Outbox(x.id).Pending); n != 0 {
		x.t.Errorf("%d messages still wait", n)
	}
}

// check opens the dialog from the session's menu.
func (x *importWindow) check() {
	x.t.Helper()
	x.click(locales.SessionMore())
	if err := x.tt.ChooseMenuItem(locales.SyncMenu()); err != nil {
		x.t.Fatalf("%v; the menu is %q", err, x.tt.Menu())
	}
	x.frame()
	x.until("the check", func() bool { return !hasTextLike(x.tt, locales.SyncChecking()) })
}

// readsEnd waits until nothing is read any more, and what follows is drawn.
func (x *importWindow) readsEnd() {
	x.t.Helper()
	x.until("the end of the reading", func() bool { return x.f.OpenHistories() == 0 })
	time.Sleep(20 * time.Millisecond)
	x.frame()
}

// The user looks at what is new before the message goes, which it does once,
// however often they click.
func TestSyncBeforeSending(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.grow(wholeHistory)
	x.hold("go on")
	x.shows(locales.SyncAdded(2), locales.SyncRange("4", "5"), "asked there", "answered there")
	x.uniqueLabels("the dialog")

	// Not now: nothing changes, and it waits.
	x.click(locales.SyncHold())
	x.lacksText(locales.SyncAdded(2))
	x.stillHeld()
	if got := x.said(); len(got) != 1 {
		t.Errorf("said %q", got)
	}

	x.click(locales.SyncReview())
	release := x.f.HoldHistory()
	x.click(locales.SyncAppendSend())
	x.shows(locales.SyncAppending())
	_ = x.tt.Click(locales.SyncAppendSend()) // disabled, it may refuse
	x.frame()
	release()
	x.answered("go on", "ask a", "asked there", "go on")
	x.shows("answered there")
	x.lacksText(locales.SyncReview())
}

// Closing the dialog while it adds sends nothing.
func TestSyncCloseWhileAdding(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.grow(wholeHistory)
	x.hold("go on")
	release := x.f.HoldHistory()
	x.click(locales.SyncAppendSend())
	x.until("the reading", func() bool { return x.f.OpenHistories() == 1 })
	x.tt.Key(0, ui.KeyEscape)
	x.frame()
	x.readsEnd()
	release()
	x.frame()
	x.stillHeld()
	if got := x.said(); len(got) != 1 {
		t.Errorf("said %q", got)
	}
}

// What came after the user looked is shown before it is added.
func TestSyncShowsWhatChanged(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.grow(wholeHistory)
	x.hold("go on")
	x.f.SetHistory(history(wholeHistory, x.native("a",
		agent.HistoryItem{Kind: agent.HistoryUser, Text: "asked there"},
		agent.HistoryItem{Kind: agent.HistoryReply, Text: "answered there"},
		agent.HistoryItem{Kind: agent.HistoryUser, Text: "asked later"})))
	x.click(locales.SyncAppendSend())
	x.until("the new check", func() bool { return exactly(x.tt, locales.SyncChanged()) && hasTextLike(x.tt, "asked later") })
	x.stillHeld()
	if got := x.said(); len(got) != 1 {
		t.Errorf("said %q", got)
	}
}

// A message taken back while the dialog was open is not sent from it.
func TestSyncTakenBack(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.grow(wholeHistory)
	x.hold("go on")
	release := x.f.HoldHistory()
	x.click(locales.SyncAppendSend())
	x.until("the reading", func() bool { return x.f.OpenHistories() == 1 })
	if _, err := x.wb.TakeBack(x.id, x.wb.Outbox(x.id).Pending[0].ID); err != nil {
		t.Fatal(err)
	}
	release()
	x.until("the notice", func() bool { return hasTextLike(x.tt, locales.SyncNotSent()) })
	if got := x.said(); !slices.Equal(got, []string{"ask a", "asked there"}) || len(x.f.Starts()) != 0 {
		t.Errorf("said %q, %d starts", got, len(x.f.Starts()))
	}
}

// A conflict is kept beside the session, once, as a snapshot that can only be
// read; going on takes the user's word that the context may differ.
func TestSyncConflict(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.rewrite(wholeHistory)
	x.hold("go on")
	x.shows(locales.ErrHistoryRewritten(), locales.SyncConflictKept(), locales.SyncDiffer(), "another answer")
	x.uniqueLabels("the dialog")

	release := x.f.HoldHistory()
	x.click(locales.SyncSnapshot())
	_ = x.tt.Click(locales.SyncSnapshot())
	x.frame()
	release()
	x.until("the snapshot", func() bool { return exactly(x.tt, locales.SyncSnapshotDone()) })
	x.click(locales.SyncRecheck())
	x.until("the check", func() bool { return x.tt.HasText(locales.SyncSnapshotOpen()) })
	if exactly(x.tt, locales.SyncSnapshot()) {
		t.Error("it can be saved twice")
	}
	all := x.wb.Sessions()
	if len(all) != 2 {
		t.Fatalf("%d sessions", len(all))
	}
	snapshot := all[slices.IndexFunc(all, func(s model.Session) bool { return s.ID != x.id })]
	if !snapshot.ReadOnly || snapshot.NativeID() != "" {
		t.Errorf("snapshot = %+v", snapshot)
	}

	_ = x.tt.Click(locales.SyncContinueSend()) // not confirmed yet
	x.frame()
	x.stillHeld()
	x.click(locales.SyncSure())
	x.click(locales.SyncContinueSend())
	x.answered("go on", "ask a", "go on")
	if now, _ := x.wb.Session(snapshot.ID); now.NativeID() != "" || !now.ReadOnly {
		t.Errorf("snapshot = %+v", now)
	}
}

// Keeping what is there sends nothing. The snapshot opens, without a composer
// and without anything to check.
func TestSyncKeepAndOpenSnapshot(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.rewrite(wholeHistory)
	x.check()
	x.click(locales.SyncKeep())
	x.lacksText(locales.SyncConflict())
	if n := len(x.wb.Sessions()); n != 1 {
		t.Errorf("%d sessions", n)
	}
	x.check()
	x.click(locales.SyncSnapshot())
	x.until("the snapshot", func() bool { return x.tt.HasText(locales.SyncSnapshotOpen()) })
	x.click(locales.SyncSnapshotOpen())
	x.shows("another answer", locales.ImportedNote())
	if x.tt.HasText(locales.MessageAgent(fakeName)) {
		t.Error("the snapshot has a composer")
	}
	x.click(locales.SessionMore())
	if menu := x.tt.Menu(); slices.Contains(menu, locales.SyncMenu()) {
		t.Errorf("menu = %q", menu)
	}
}

// When the native session cannot be read there is nothing to save, but the
// user can check again, or go on.
func TestSyncUnreadable(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.f.SetHistory(history(wholeHistory))
	x.hold("go on")
	x.shows(locales.SyncUnreadableKept(), locales.ErrHistoryNotFound(), locales.SyncRecheck())
	x.lacksText(locales.SyncSnapshot())

	// Read again, there is nothing new: the message can go.
	x.f.SetHistory(history(wholeHistory, x.native("a")))
	x.click(locales.SyncRecheck())
	x.until("the check", func() bool { return exactly(x.tt, locales.SyncCurrent()) })
	x.stillHeld()
	x.click(locales.SyncSend())
	x.answered("go on", "ask a", "go on")
}

// What cannot be resumed after all is told as ever.
func TestSyncContinueCannotResume(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.rewrite(agent.HistorySupport{List: true, Read: true})
	x.f.FailResumes("lost")
	x.hold("go on")
	x.shows(locales.SyncCannotResume())
	x.click(locales.SyncSure())
	x.click(locales.SyncContinueSend())
	x.until("the banner", func() bool { return exactly(x.tt, locales.CannotResume()) })
	if n := len(x.wb.Outbox(x.id).Pending); n != 1 {
		t.Errorf("%d messages wait", n)
	}
}

// The first of the queue waits as well, and the queue goes on from it.
func TestSyncQueue(t *testing.T) {
	x := newSyncWindow(t, wholeHistory)
	x.grow(wholeHistory)
	if err := x.wb.QueueMessage(x.id, workbench.Outgoing{Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	x.until("the banner", func() bool {
		return x.tt.HasText(locales.SyncReview()) && x.wb.Queue(x.id).Paused == workbench.PausedItem
	})
	x.click(locales.SyncReview())
	x.shows(locales.SyncWaiting("queued"))
	x.click(locales.SyncAppendSend())
	x.answered("queued", "ask a", "asked there", "queued")
	if n := len(x.wb.Queue(x.id).Items); n != 0 {
		t.Errorf("%d still queued", n)
	}
}

// One that can only be read is checked by hand, and never offers to go on. The
// same in both languages.
func TestSyncReadOnly(t *testing.T) {
	for _, tag := range []string{"zh-Hans", "en"} {
		t.Run(tag, func(t *testing.T) {
			inLocale(t, tag)
			support := agent.HistorySupport{List: true, Read: true}
			x := newSyncWindow(t, support)
			x.check()
			x.shows(locales.SyncCurrent())
			x.click(locales.ImportClose())

			x.grow(support)
			x.check()
			x.shows(locales.SyncAdded(2))
			x.uniqueLabels("what is new")
			x.click(locales.Cancel())
			if got := x.said(); len(got) != 1 {
				t.Errorf("canceled, said %q", got)
			}
			x.check()
			x.click(locales.SyncAppend())
			x.until("the end", func() bool { return exactly(x.tt, locales.SyncDone(2)) })
			x.click(locales.ImportClose())
			x.shows("answered there")
			x.check()
			x.shows(locales.SyncCurrent())
			x.click(locales.ImportClose())
			if got := x.said(); !slices.Equal(got, []string{"ask a", "asked there"}) {
				t.Errorf("said %q", got)
			}

			x.rewrite(support)
			x.check()
			x.shows(locales.SyncConflictKept(), locales.SyncSnapshot())
			x.lacksText(locales.SyncSure(), locales.SyncContinue())
			x.uniqueLabels("the conflict")
			if len(x.f.Starts()) != 0 {
				t.Error("a native session was started")
			}
		})
	}
}
