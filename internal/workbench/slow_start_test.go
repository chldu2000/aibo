package workbench_test

import (
	"errors"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/workbench"
)

// result waits for what a background send gives done.
func result(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(time.Minute):
		t.Fatal("the send never finished")
		return nil
	}
}

// Sending without waiting returns while the Agent is still starting: the
// session is running, nothing is recorded yet, and the message goes once
// it has started.
func TestSendWithoutWaitingForTheStart(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	release := b.fake.HoldStarts()
	defer release()

	done := make(chan error, 1)
	if err := b.SendMessageAsync(s.ID, workbench.Outgoing{Text: "你好"}, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	if !b.Status(s.ID).Running {
		t.Error("not running while the Agent starts")
	}
	if n := len(b.messages(t, s.ID)); n != 0 {
		t.Errorf("%d messages recorded before the start", n)
	}
	if err := b.SendMessageAsync(s.ID, workbench.Outgoing{Text: "再一条"}, nil); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("a second message while starting: %v", err)
	}

	release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "好"})
	sc.endTurn()
	b.idle(t, s.ID)
	if ms := b.messages(t, s.ID); len(ms) != 2 || ms[0].Text != "你好" || ms[1].Text != "好" {
		t.Errorf("messages = %+v", ms)
	}
}

// What is wrong with a message is told at once, and not to done; a start
// that fails is told to done, with nothing recorded.
func TestSendWithoutWaitingFails(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)

	done := make(chan error, 1)
	err := b.SendMessageAsync(s.ID, workbench.Outgoing{Text: "  "}, func(err error) { done <- err })
	if !errors.Is(err, workbench.ErrEmptyMessage) {
		t.Errorf("an empty message: %v", err)
	}
	if len(done) != 0 {
		t.Errorf("done heard %v", <-done)
	}

	release := b.fake.HoldStarts()
	defer release()
	boom := errors.New("boom")
	b.fake.FailStarts(boom)
	if err := b.SendMessageAsync(s.ID, workbench.Outgoing{Text: "你好"}, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	release()
	if err := result(t, done); !errors.Is(err, boom) {
		t.Errorf("the start's failure: %v", err)
	}
	if st := b.Status(s.ID); st.Running || st.Error == nil {
		t.Errorf("status = %+v", st)
	}
	if n := len(b.messages(t, s.ID)); n != 0 {
		t.Errorf("%d messages recorded", n)
	}
}

// Compacting without waiting, by the menu or by the command, returns
// while the Agent is still starting, and compacts once it has started.
func TestCompactWithoutWaitingForTheStart(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := openWith(t, dir, sc.respond, workbench.Options{})
	_, s := newSession(t, b)
	converse(t, b, sc, s.ID, "你好", "好")
	b.Close()

	compacts := []struct {
		name    string
		compact func(b *bench, done func(error)) error
	}{
		{"menu", func(b *bench, done func(error)) error { return b.CompactAsync(s.ID, done) }},
		{"command", func(b *bench, done func(error)) error {
			b.fake.SetCommands(controlCmds, false)
			b.CommandList(s.ID, src, workbench.LoadCommands)
			b.waitCommands(t, s.ID)
			return b.SendMessageAsync(s.ID, workbench.Outgoing{Command: "compact"}, done)
		}},
	}
	for i, c := range compacts {
		// Opened again: no native session runs.
		b := openWith(t, dir, sc.respond, workbench.Options{})
		release := b.fake.HoldStarts()
		done := make(chan error, 1)
		if err := c.compact(b, func(err error) { done <- err }); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !b.Status(s.ID).Running {
			t.Errorf("%s: not running while the Agent starts", c.name)
		}
		if len(done) != 0 {
			t.Errorf("%s: done before the start: %v", c.name, <-done)
		}
		release()
		if err := result(t, done); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		b.idle(t, s.ID)
		if ms := b.Markers(s.ID); len(ms) != i+1 || ms[i].Trigger != "manual" {
			t.Errorf("%s: markers = %+v", c.name, ms)
		}
		b.Close()
	}
}

// Retrying without waiting returns while the Agent is still starting.
func TestRetryWithoutWaitingForTheStart(t *testing.T) {
	sc := newScript()
	b := openWith(t, t.TempDir(), sc.respond, workbench.Options{})
	defer b.Close()
	_, s := newSession(t, b)
	converse(t, b, sc, s.ID, "你好", "好")
	// Opened again: no native session runs, and Retry starts one.
	b.Close()

	b = openWith(t, b.dir, sc.respond, workbench.Options{})
	defer b.Close()
	release := b.fake.HoldStarts()
	defer release()
	done := make(chan error, 1)
	if err := b.RetryAsync(s.ID, func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	if !b.Status(s.ID).Running {
		t.Error("not running while the Agent starts")
	}
	release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	sc.endTurn()
	b.idle(t, s.ID)
	if turns, _ := sc.received(); len(turns) != 2 || turns[1].Text != "你好" {
		t.Errorf("turns = %+v", turns)
	}
}
