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
	// Else the message would be the title too.
	wb.Rename(s.ID, "慢启动")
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
	if x.count("你好") != 1 || !hasTextLike(x.tt, "正在启动 Agent") {
		t.Errorf("the message, or that the Agent starts, does not show: %q", x.tt.Texts())
	}
	x.release()
	x.until("the reply", func() bool { return x.tt.HasText("回复：你好") })
	if x.count("你好") != 1 || hasTextLike(x.tt, "正在启动 Agent") {
		t.Errorf("the message shows twice, or the Agent still starts: %q", x.tt.Texts())
	}

	// Connected, the next goes without a start.
	x.send("再来")
	x.until("the next reply", func() bool { return x.tt.HasText("回复：再来") })
	if x.count("再来") != 1 {
		t.Errorf("the message does not show once: %q", x.tt.Texts())
	}
}

// count is how many texts of the window say exactly words.
func (x *slowStart) count(words string) int {
	n := 0
	for _, s := range x.tt.Texts() {
		if s == words {
			n++
		}
	}
	return n
}

func (x *slowStart) click(label string) {
	x.t.Helper()
	if err := x.tt.Click(label); err != nil {
		x.t.Fatalf("%v; the window shows %q", err, x.tt.Texts())
	}
	x.frame()
}

// The first frame after Enter shows the message, whether the Agent runs
// already or not: it never waits for a change to come.
func TestSentMessageShowsInTheNextFrame(t *testing.T) {
	x := newSlowStart(t)
	x.release()
	for _, words := range []string{"第一", "第二", "第三"} {
		x.click("给 假 Agent 发消息")
		x.tt.Type(words)
		x.tt.Key(0, ui.KeyEnter)
		for i := 0; i < 20; i++ {
			x.tt.Frame()
			if n := x.count(words); n != 1 {
				t.Fatalf("frame %d shows %q %d times: %q", i, words, n, x.tt.Texts())
			}
		}
		x.until("the reply", func() bool { return x.tt.HasText("回复：" + words) })
	}
}

// Messages whose Agent fails to start stay in the session, apart from the
// next draft: one is sent again, another goes back to the composer.
func TestSlowStartFailureKeepsTheMessages(t *testing.T) {
	x := newSlowStart(t)
	x.f.FailStarts(errors.New("boom"))
	x.send("你好")
	x.tt.Type("下一份草稿")
	x.frame()
	x.release()
	x.until("the failure", func() bool { return x.tt.HasText("boom") && !x.wb.Status(x.id).Running })
	if ms, _ := x.wb.Messages(x.id); len(ms) != 0 {
		t.Errorf("a message not sent was recorded: %+v", ms)
	}
	if x.count("你好") != 1 || x.count("未发送") != 1 || draft(x.tt) != "下一份草稿" {
		t.Errorf("draft %q; the window shows %q", draft(x.tt), x.tt.Texts())
	}
	// The draft is not written over.
	x.tt.Click("取回编辑第 1 条未发送的消息")
	x.frame()
	if n := len(x.wb.Outbox(x.id).Pending); n != 1 || draft(x.tt) != "下一份草稿" {
		t.Errorf("taken back over a draft: %q", x.tt.Texts())
	}

	// The draft fails as well, and goes back to the composer, whole.
	x.click("给 假 Agent 发消息")
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	x.until("the second failure", func() bool { return x.count("未发送") == 2 })
	x.click("取回编辑第 2 条未发送的消息")
	if x.count("未发送") != 1 || draft(x.tt) != "下一份草稿" {
		t.Errorf("not taken back: %q", x.tt.Texts())
	}

	x.f.FailStarts(nil)
	x.click("重试第 1 条未发送的消息")
	x.until("the reply", func() bool { return x.tt.HasText("回复：你好") })
	if x.count("未发送") != 0 || x.count("你好") != 1 || draft(x.tt) != "下一份草稿" {
		t.Errorf("after the retry: %q", x.tt.Texts())
	}
	x.click("给 假 Agent 发消息")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the draft's reply", func() bool { return x.tt.HasText("回复：下一份草稿") })
}

// Stop cancels a message whose Agent starts at once, in a session left
// and come back to as well.
func TestSlowStartStop(t *testing.T) {
	x := newSlowStart(t)
	other, _ := x.wb.NewSession(x.wb.Workspaces()[0].ID, fake.Kind, "")
	x.wb.Rename(other.ID, "另一个会话")
	x.wb.Rename(x.id, "这个会话")
	x.frame()
	x.send("你好")
	x.click("另一个会话")
	if x.count("你好") != 0 {
		t.Errorf("the message shows in another session: %q", x.tt.Texts())
	}
	x.click("这个会话")
	if x.count("你好") != 1 || !hasTextLike(x.tt, "正在启动 Agent") {
		t.Errorf("the message is gone: %q", x.tt.Texts())
	}
	x.click("停止")
	if x.count("已取消") != 1 || hasTextLike(x.tt, "正在启动 Agent") {
		t.Errorf("not canceled: %q", x.tt.Texts())
	}
	x.click("重试第 1 条未发送的消息")
	x.release()
	x.until("the reply", func() bool { return x.tt.HasText("回复：你好") })
	if ms, _ := x.wb.Messages(x.id); len(ms) != 2 || x.count("已取消") != 0 {
		t.Errorf("messages = %+v; %q", ms, x.tt.Texts())
	}
}

// A reference alone, and a command, show as they were sent, and go back to
// the composer whole.
func TestTakeBackReferenceAndCommand(t *testing.T) {
	x := newSlowStart(t)
	x.release()
	x.send("来源")
	x.until("the reply", func() bool { return x.tt.HasText("回复：来源") && !x.wb.Status(x.id).Running })
	tgt, _ := x.wb.NewSession(x.wb.Workspaces()[0].ID, fake.Kind, "")
	x.wb.Rename(tgt.ID, "目标会话")
	if _, err := x.wb.ReferenceSession(x.id, tgt.ID); err != nil {
		t.Fatal(err)
	}
	x.f.FailStarts(errors.New("boom"))
	x.frame()
	x.click("目标会话")
	x.click("给 假 Agent 发消息")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the failure", func() bool { return x.count("未发送") == 1 })
	if !hasTextLike(x.tt, "慢启动") || x.tt.HasText("移除引用") {
		t.Errorf("the reference is not the message's: %q", x.tt.Texts())
	}
	x.click("取回编辑第 1 条未发送的消息")
	if x.count("未发送") != 0 || !x.tt.HasText("移除引用") {
		t.Errorf("the reference did not come back: %q", x.tt.Texts())
	}
	x.click("移除引用")

	x.f.SetCommands([]agent.Command{{Name: "review", Description: "看一遍"}}, false)
	x.click("给 假 Agent 发消息")
	x.tt.Type("/rev")
	x.until("the commands", func() bool { return x.tt.HasText("看一遍") })
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	x.tt.Type("改动")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the failure", func() bool { return x.count("未发送") == 1 })
	if x.count("/review") != 1 || x.count("改动") != 1 || draft(x.tt) != "" {
		t.Errorf("the command does not show: %q", x.tt.Texts())
	}
	x.click("取回编辑第 1 条未发送的消息")
	if x.count("移除命令 /review") != 1 || draft(x.tt) != "改动" {
		t.Errorf("draft %q; the window shows %q", draft(x.tt), x.tt.Texts())
	}
}

// A message recorded whose sending fails stays as it is: the failure
// shows, and nothing offers to send it again.
func TestFailedSendInTheWindow(t *testing.T) {
	x := newSlowStart(t)
	x.release()
	x.f.FailSends(errors.New("broken pipe"))
	x.send("你好")
	x.until("the failure", func() bool { return hasTextLike(x.tt, "broken pipe") })
	if x.count("你好") != 1 || x.count("未发送") != 0 || x.count("重试") != 0 {
		t.Errorf("the window shows %q", x.tt.Texts())
	}
}

// The same in English.
func TestSlowStartInEnglish(t *testing.T) {
	inLocale(t, "en")
	x := newSlowStart(t)
	x.click("Message 假 Agent")
	x.tt.Type("hello")
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	if !hasTextLike(x.tt, "Starting the Agent") {
		t.Errorf("the window shows %q", x.tt.Texts())
	}
	x.click("Stop")
	for _, want := range []string{"hello", "Canceled", "Retry", "Edit"} {
		if x.count(want) != 1 {
			t.Errorf("the window lacks %q: %q", want, x.tt.Texts())
		}
	}
	x.click("Take unsent message 1 back to edit")
	back := false
	for _, a := range x.tt.AccessAll() {
		back = back || a.Role == ui.RoleTextField && a.Value == "hello"
	}
	if x.count("Canceled") != 0 || !back {
		t.Errorf("not taken back: %q", x.tt.Texts())
	}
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
