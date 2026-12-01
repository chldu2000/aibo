package shell_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// slowStart is a window on a session whose Agent does not start until
// released.
type slowStart struct {
	t       *testing.T
	f       *fake.Agent
	wb      *workbench.Workbench
	id      string
	tt      *ui.Tester
	release func()
}

func newSlowStart(t *testing.T) *slowStart {
	respond := func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		emit(agent.ReplyDone{ReplyID: "r", Text: "回复：" + turn.Text})
	}
	f := fake.New(respond)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "")
	x := &slowStart{t: t, f: f, wb: wb, id: s.ID, tt: ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900)}
	x.release = f.HoldStarts()
	t.Cleanup(x.release)
	x.frame()
	return x
}

func (x *slowStart) frame() {
	for i := 0; i < 3; i++ {
		x.tt.Frame()
		x.tt.Advance(time.Second)
	}
}

// send types words in the composer and presses Enter, which must not wait
// for the Agent to start.
func (x *slowStart) send(words string) {
	x.t.Helper()
	if err := x.tt.Click("给 假 Agent 发消息"); err != nil {
		x.t.Fatalf("%v; the window shows %q", err, x.tt.Texts())
	}
	x.frame()
	x.tt.Type(words)
	done := make(chan struct{})
	go func() {
		x.tt.Key(0, ui.KeyEnter)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		x.release()
		<-done
		x.t.Fatal("the window froze while the Agent started")
	}
	x.frame()
}

// until draws frames until ok, which the workbench's goroutines bring
// about.
func (x *slowStart) until(what string, ok func() bool) {
	x.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			x.t.Fatalf("%s did not happen; the window shows %q", what, x.tt.Texts())
		}
		time.Sleep(10 * time.Millisecond)
		x.frame()
	}
}

// The window keeps answering while an Agent is slow to start, shows the
// turn under way, and the words go out once it has started.
func TestSlowStartKeepsTheWindowResponsive(t *testing.T) {
	x := newSlowStart(t)
	x.send("你好")
	if !x.tt.HasText("停止") {
		t.Errorf("no way to stop while the Agent starts: %q", x.tt.Texts())
	}
	if x.tt.HasText("你好") {
		t.Errorf("the words stayed in the composer: %q", x.tt.Texts())
	}
	x.release()
	x.until("the reply", func() bool { return x.tt.HasText("回复：你好") })
}

// Words whose Agent fails to start come back to the composer, with what
// went wrong: Enter sends them again.
func TestSlowStartFailureGivesTheWordsBack(t *testing.T) {
	x := newSlowStart(t)
	x.f.FailStarts(errors.New("boom"))
	x.send("你好")
	x.release()
	x.until("the failure", func() bool { return x.tt.HasText("boom") && !x.wb.Status(x.id).Running })
	if ms, _ := x.wb.Messages(x.id); len(ms) != 0 {
		t.Errorf("a message not sent was recorded: %+v", ms)
	}

	x.f.FailStarts(nil)
	x.tt.Key(0, ui.KeyEnter)
	x.until("the reply", func() bool { return x.tt.HasText("回复：你好") })
}

// Compacting from the menu does not wait for the Agent to start either.
func TestSlowStartCompactKeepsTheWindowResponsive(t *testing.T) {
	respond := func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		emit(agent.ReplyDone{ReplyID: "r", Text: "回复：" + turn.Text})
	}
	dir := t.TempDir()
	wb, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(respond)}})
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "")
	if err := wb.Send(s.ID, "你好"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); wb.Status(s.ID).Running; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the turn did not end")
		}
	}
	wb.Close()

	// Opened again: compacting starts the Agent.
	f := fake.New(respond)
	wb, err = workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	x := &slowStart{t: t, f: f, wb: wb, id: s.ID, tt: ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900)}
	x.release = f.HoldStarts()
	t.Cleanup(x.release)
	x.frame()
	if err := x.tt.Click("会话的更多操作"); err != nil {
		t.Fatalf("%v; the window shows %q", err, x.tt.Texts())
	}
	x.frame()
	done := make(chan struct{})
	go func() {
		x.tt.ChooseMenuItem("压缩上下文")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		x.release()
		<-done
		t.Fatal("the window froze while the Agent started")
	}
	x.frame()
	if !x.tt.HasText("停止") {
		t.Errorf("no way to stop while the Agent starts: %q", x.tt.Texts())
	}
	x.release()
	x.until("the compaction", func() bool { return x.tt.HasText("上下文已压缩 · 手动 · 1.0k → 100 tokens") })
}
