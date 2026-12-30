package shell_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// cmdEnter is Ctrl+Enter as the window names it.
var cmdEnter = func() string {
	if runtime.GOOS == "darwin" {
		return "⌘Enter"
	}
	return "Ctrl+Enter"
}()

// newSteerWindow is a window on a session whose Agent takes words into its
// turns, with "一" running.
func newSteerWindow(t *testing.T) *queueWindow {
	x := newQueueWindow(t)
	x.f.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: {Steer: true, WhileRunning: true, Acknowledged: true}})
	x.send("一")
	x.received("一")
	x.until("the turn to take messages", func() bool { return x.wb.CanSteer(x.id, workbench.Outgoing{}) == nil })
	x.frame()
	return x
}

// key types words into the composer and presses Enter with mods.
func (x *queueWindow) key(words string, mods ui.Modifiers) {
	x.t.Helper()
	x.click("给 假 Agent 发消息")
	x.tt.Type(words)
	x.frame()
	x.tt.Key(mods, ui.KeyEnter)
	x.frame()
}

func (x *queueWindow) steered() string {
	var out []string
	for _, turn := range x.f.Steers() {
		out = append(out, turn.Text)
	}
	return strings.Join(out, "|")
}

// While the Agent works, Enter queues and Ctrl+Enter steers, as the buttons
// say; what joined the turn is among its messages, marked.
func TestSteerInTheWindow(t *testing.T) {
	x := newSteerWindow(t)
	x.has("排队（Enter）", "插话（"+cmdEnter+"）", "Enter 排队 · "+cmdEnter+" 插话")
	if x.count("插话") != 0 || x.count("发送") != 0 {
		t.Errorf("the window shows %q", x.tt.Texts())
	}
	x.key("二", ui.Cmd)
	x.until("it to join", func() bool { return x.count("插话") == 1 && x.queued() == "" })
	if x.steered() != "二" || draft(x.tt) != "" {
		t.Errorf("steered %q, draft %q", x.steered(), draft(x.tt))
	}
	x.key("三", 0)
	if x.queued() != "三" || x.steered() != "二" {
		t.Errorf("queue %q, steered %q", x.queued(), x.steered())
	}
	x.click("给 假 Agent 发消息")
	x.tt.Type("四")
	x.frame()
	x.click("插话（" + cmdEnter + "）")
	x.until("the click", func() bool { return x.steered() == "二|四" })
	if draft(x.tt) != "" {
		t.Errorf("draft %q", draft(x.tt))
	}
	// One of the queue goes, too, and leaves the next draft alone.
	x.click("给 假 Agent 发消息")
	x.tt.Type("草稿")
	x.frame()
	x.click("把第 1 条待发消息改为插话")
	x.until("the queued one", func() bool { return x.steered() == "二|四|三" && x.queued() == "" })
	if draft(x.tt) != "草稿" {
		t.Errorf("draft %q", draft(x.tt))
	}
}

// The setting swaps the two keys, but Enter always queues behind a queue
// that is paused.
func TestEnterSteersInTheWindow(t *testing.T) {
	x := newSteerWindow(t)
	st := x.wb.Settings()
	st.EnterSteers = true
	if err := x.wb.SetSettings(st); err != nil {
		t.Fatal(err)
	}
	x.frame()
	x.has("插话（Enter）", "排队（"+cmdEnter+"）", "Enter 插话 · "+cmdEnter+" 排队")
	x.key("二", 0)
	x.until("it to join", func() bool { return x.steered() == "二" })
	x.key("三", ui.Cmd)
	if x.queued() != "三" {
		t.Errorf("queue %q", x.queued())
	}
	x.click("暂停队列")
	x.has("排队（Enter）", "插话（"+cmdEnter+"）")
	x.key("四", 0)
	if x.queued() != "三|四" || x.steered() != "二" {
		t.Errorf("queue %q, steered %q", x.queued(), x.steered())
	}
}

// A key does what the window last showed, or nothing: with the turn over
// since, or no steering at all, the draft stays, with the reason.
func TestSteerRefusedInTheWindow(t *testing.T) {
	x := newSteerWindow(t)
	x.click("给 假 Agent 发消息")
	x.tt.Type("二")
	x.frame()
	x.ends <- struct{}{}
	for x.wb.Status(x.id).Running { // with no frame between
		runtime.Gosched()
	}
	x.tt.Key(ui.Cmd, ui.KeyEnter)
	x.frame()
	if draft(x.tt) != "二" || x.steered() != "" || x.queued() != "" || !hasTextLike(x.tt, "Agent 现在不能接收插话") {
		t.Errorf("draft %q, steered %q, queue %q: %q", draft(x.tt), x.steered(), x.queued(), x.tt.Texts())
	}
	x.received("一")

	x = newQueueWindow(t)
	x.send("一")
	x.received("一")
	x.has("排队（Enter）", "Enter 排队")
	x.key("二", ui.Cmd)
	if draft(x.tt) != "二" || x.queued() != "" || !hasTextLike(x.tt, "可以改为排队") {
		t.Errorf("draft %q, queue %q: %q", draft(x.tt), x.queued(), x.tt.Texts())
	}
}

// A message on its way can only be waited for; one that did not join is
// tried again or queued, as the user says.
func TestSteerStatesInTheWindow(t *testing.T) {
	x := newSteerWindow(t)
	type held struct {
		id   string
		emit func(agent.Event)
	}
	got := make(chan held, 4)
	x.f.SteerWith(func(turn agent.Turn, emit func(agent.Event)) error {
		got <- held{turn.ID, emit}
		return nil
	})
	x.key("二", ui.Cmd)
	h := <-got
	x.has("正在发送", "二")
	x.lacks("移除第 1 条待发消息", "编辑第 1 条待发消息", "把第 1 条待发消息改为插话", "重试第 1 条待发消息的插话")
	h.emit(agent.SteerFailed{InputID: h.id, Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
	x.until("the failure", func() bool { return x.tt.HasText("插话没有成功：Agent 没有收到") })
	x.has("当时没有可以插话的轮次。", "把第 1 条待发消息转为排队", "移除第 1 条待发消息")
	x.click("重试第 1 条待发消息的插话")
	h = <-got
	h.emit(agent.SteerFailed{InputID: h.id, Err: errors.New("lost")})
	x.until("the unknown", func() bool { return hasTextLike(x.tt, "发送结果未知") })
	x.lacks("lost")
	x.click("把第 1 条待发消息转为排队")
	if q := x.wb.Queue(x.id); len(q.Items) != 1 || q.Items[0].State != model.QueuedWaiting || q.Paused != workbench.PausedUnknown {
		t.Errorf("queue = %+v", q)
	}
}

// The setting is on the general page.
func TestEnterSteersSetting(t *testing.T) {
	x := newQueueWindow(t)
	x.tt.Key(ui.Cmd, ui.KeyComma)
	x.frame()
	x.click("Agent 工作时按 Enter 插话（开关）")
	if !x.wb.Settings().EnterSteers {
		t.Error("the switch changed nothing")
	}
}

// Signed out in a turn that had messages steered into it, the retry says
// what it sends again.
func TestRetrySaysWhatItSends(t *testing.T) {
	x := newSteerWindow(t)
	x.key("二", ui.Cmd)
	x.until("it to join", func() bool { return x.queued() == "" && len(x.f.Steers()) == 1 })
	x.f.SteerWith(func(_ agent.Turn, emit func(agent.Event)) error {
		emit(agent.NotLoggedIn{})
		return agent.Undelivered(agent.ErrNotLoggedIn)
	})
	x.key("三", ui.Cmd)
	x.until("the sign-out", func() bool { return x.wb.Status(x.id).NeedsLogin })
	x.ends <- struct{}{}
	x.until("the banner", func() bool { return hasTextLike(x.tt, "重试会再次发送“一”，不会重发插话") })
}

// The same in English.
func TestSteerInEnglish(t *testing.T) {
	inLocale(t, "en")
	x := newQueueWindow(t)
	x.f.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: {Steer: true}})
	x.click("Message 假 Agent")
	x.tt.Type("one")
	x.tt.Key(0, ui.KeyEnter)
	x.received("one")
	x.until("the turn to take messages", func() bool { return x.tt.HasText("Steer (" + cmdEnter + ")") })
	x.has("Queue (Enter)", "Enter queues · "+cmdEnter+" steers")
	x.tt.Type("two")
	x.tt.Key(ui.Cmd, ui.KeyEnter)
	x.until("it to join", func() bool { return x.tt.HasText("Steered in") })
	x.tt.Type("three")
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	x.has("Steer with queued message 1 instead")
}
