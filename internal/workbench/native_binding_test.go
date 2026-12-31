package workbench_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/chldu2000/aibo/internal/workbench"
)

// spendNativeID uses up the next ID of b's fake. A fake counts from one again
// after a restart, where a real Agent does not give an ID twice.
func (b *bench) spendNativeID(t *testing.T) {
	t.Helper()
	s, err := b.fake.Start(t.Context(), agent.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// importNative imports a native session of the fake's while b runs, as
// another window does.
func importNative(t *testing.T, b *bench, workspace, id, native string) error {
	t.Helper()
	st, err := store.Open(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	return st.ImportSession(store.NewImport{
		Session: model.Session{ID: id, WorkspaceID: workspace, Agent: fake.Kind, CreatedAt: now, ActiveAt: now,
			Import: &model.Import{Source: agent.HistorySource{Agent: fake.Kind}, NativeID: native, At: now}},
		Boundary: "1:1:aa",
		History:  store.ImportedHistory{Messages: []model.Message{{Seq: 1, Kind: model.UserMessage, State: model.Done, Text: "elsewhere"}}},
	})
}

// refused waits until the session was refused the native session that other
// has.
func (b *bench) refused(t *testing.T, id, other string) {
	t.Helper()
	b.waitFor(t, "the refusal", func() bool { st := b.Status(id); return !st.Running && st.Error != nil })
	st := b.Status(id)
	var managed *store.ManagedError
	if !errors.As(st.Error, &managed) || managed.SessionID != other || st.Connected {
		t.Errorf("status = %+v, want the native session to be of %s", st, other)
	}
}

// A new session whose Agent names a native session imported meanwhile does
// not go on in it. The message is kept once, and the next starts anew.
func TestNewSessionRefusedAnImportedNative(t *testing.T) {
	b := open(t, t.TempDir(), echoes)
	defer b.Close()
	ws, s := newSession(t, b)
	if err := importNative(t, b, ws.ID, "imported", "fake-native-1"); err != nil {
		t.Fatal(err)
	}
	// Refused before the message is recorded, or after.
	b.Send(s.ID, "one")
	b.refused(t, s.ID, "imported")
	if x, _ := b.Session(s.ID); len(x.NativeIDs) != 0 {
		t.Errorf("native sessions = %v", x.NativeIDs)
	}
	if n := len(b.messages(t, s.ID)) + len(b.Outbox(s.ID).Pending); n != 1 {
		t.Errorf("%d messages: %+v, outbox %+v", n, b.messages(t, s.ID), b.Outbox(s.ID))
	}

	b.say(t, s.ID, "two")
	if st := b.Status(s.ID); st.Error != nil || !st.Connected {
		t.Errorf("the next message: %+v", st)
	}
	x, _ := b.Session(s.ID)
	if x.NativeID() != "fake-native-2" {
		t.Errorf("native sessions = %v", x.NativeIDs)
	}
	// The other way round, the import is refused.
	var managed *store.ManagedError
	if err := importNative(t, b, ws.ID, "again", x.NativeID()); !errors.As(err, &managed) || managed.SessionID != s.ID {
		t.Errorf("importing it: %v", err)
	}
}

// An Agent that moves on to another session's native session in a turn is cut
// off there, however much it still tells; the session resumes its own.
func TestTurnCutOffInAnotherSessionsNative(t *testing.T) {
	b := open(t, t.TempDir(), func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		if turn.Text != "go" {
			emit(agent.ReplyDone{ReplyID: "r", Text: "re: " + turn.Text})
			return
		}
		emit(agent.ReplyDelta{ReplyID: "r", Text: "partial"})
		emit(agent.NativeSessionStarted{ID: "taken"})
		// More than the fake holds: closing it waits until this is taken.
		for range 600 {
			emit(agent.ReplyDelta{ReplyID: "r", Text: "."})
		}
		<-ctx.Done()
	})
	defer b.Close()
	ws, s := newSession(t, b)
	b.say(t, s.ID, "one")
	before, _ := b.Session(s.ID)
	if err := importNative(t, b, ws.ID, "imported", "taken"); err != nil {
		t.Fatal(err)
	}
	b.Send(s.ID, "go")
	b.refused(t, s.ID, "imported")
	check(t, b.messages(t, s.ID),
		want{1, model.UserMessage, model.Done, "one"}, want{2, model.AgentReply, model.Done, "re: one"},
		want{3, model.UserMessage, model.Done, "go"}, want{4, model.AgentReply, model.Interrupted, "partial"})
	if ts, err := b.Turns(s.ID); err != nil || len(ts) != 2 || ts[1].Reason != agent.EndUnknown {
		t.Errorf("turns = %+v, %v", ts, err)
	}
	if x, _ := b.Session(s.ID); !slices.Equal(x.NativeIDs, before.NativeIDs) {
		t.Errorf("native sessions = %v, want %v", x.NativeIDs, before.NativeIDs)
	}

	b.say(t, s.ID, "two")
	starts := b.fake.Starts()
	if last := starts[len(starts)-1]; len(starts) != 2 || last.ResumeID != before.NativeID() {
		t.Errorf("starts = %+v", starts)
	}
}

// A fork, and a session gone back, that are refused their new native session
// still branch off where they were to.
func TestRefusedForksBranchOffAgain(t *testing.T) {
	for name, branch := range map[string]func(*testing.T, *bench, model.Session) model.Session{
		"fork": func(t *testing.T, b *bench, s model.Session) model.Session {
			x, err := b.ForkFrom(s.ID, 2, "")
			if err != nil {
				t.Fatal(err)
			}
			b.Send(x.ID, "refused")
			return x
		},
		"gone back": func(t *testing.T, b *bench, s model.Session) model.Session {
			b.goBack(t, s.ID, 3, justContext)
			return s
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := branching(t, t.TempDir())
			ws, s := newSession(t, b)
			b.say(t, s.ID, "one")
			b.say(t, s.ID, "two")
			before, _ := b.Session(s.ID)
			at := agent.ForkPoint{NativeID: before.NativeID(), Boundary: "end-1"}
			if err := importNative(t, b, ws.ID, "imported", "fake-native-2"); err != nil {
				t.Fatal(err)
			}
			x := branch(t, b, s)
			b.refused(t, x.ID, "imported")
			if now, _ := b.Session(x.ID); now.NativeID() != "" || now.ForkPoint() == nil || *now.ForkPoint() != at {
				t.Errorf("native sessions = %v, fork point %+v", now.NativeIDs, now.ForkPoint())
			}

			b.say(t, x.ID, "three")
			starts := b.fake.Starts()
			if f := starts[len(starts)-1].Fork; f == nil || *f != at {
				t.Errorf("branched off at %+v, want %+v", f, at)
			}
			if now, _ := b.Session(x.ID); now.NativeID() != "fake-native-3" || now.ForkPoint() != nil {
				t.Errorf("native sessions = %v", now.NativeIDs)
			}
		})
	}
}

// A message of the queue that was not recorded goes back to it, and nothing
// is sent after it by itself; it is never lost, nor sent twice.
func TestRefusedQueuedMessageIsKept(t *testing.T) {
	b, sc, s := reopened(t, "two", "three")
	x, _ := b.Session(s.ID)
	b.fake.FailResumes("lost")
	b.ResumeQueue(s.ID)
	b.waitFor(t, "the failed resume", func() bool { return b.Status(s.ID).ResumeFailed != nil })
	if err := b.ClearQueue(s.ID, b.Queue(s.ID).Revision); err != nil {
		t.Fatal(err)
	}
	if err := b.Recover(s.ID, workbench.Fresh); err != nil {
		t.Fatal(err)
	}
	b.spendNativeID(t)
	if err := importNative(t, b, x.WorkspaceID, "imported", "fake-native-2"); err != nil {
		t.Fatal(err)
	}
	before := len(b.messages(t, s.ID))
	release := b.fake.HoldStarts()
	done := sendHeld(t, b, s.ID, workbench.Outgoing{Text: "four"})
	queueUp(t, b, s.ID, "five")
	release()
	<-done
	b.refused(t, s.ID, "imported")
	if n := len(b.messages(t, s.ID)) - before + len(b.Outbox(s.ID).Pending); n != 1 {
		t.Errorf("the message is there %d times", n)
	}
	if q := b.Queue(s.ID); len(q.Items) != 1 || q.Items[0].Text != "five" || q.Paused == workbench.NotPaused {
		t.Errorf("queue = %+v", q)
	}
	if got := gotText(sc); got != "" && got != "four" {
		t.Errorf("the Agent got %q", got)
	}
}
