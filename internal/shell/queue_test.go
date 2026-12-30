package shell_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// queueWindow is a window on a session whose turns run until end.
type queueWindow struct {
	*slowStart
	ends chan struct{}

	mu  sync.Mutex
	got []string
}

func newQueueWindow(t *testing.T) *queueWindow {
	x := &queueWindow{ends: make(chan struct{})}
	f := fake.New(func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, _ func(agent.Event)) {
		x.mu.Lock()
		x.got = append(x.got, turn.Text)
		x.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-x.ends:
		}
	})
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "")
	wb.Rename(s.ID, "排队的会话")
	x.slowStart = &slowStart{t: t, f: f, wb: wb, id: s.ID, tt: ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900), release: func() {}}
	x.frame()
	return x
}

// received waits until the Agent got just these messages.
func (x *queueWindow) received(words string) {
	x.t.Helper()
	x.until("the Agent getting "+words, func() bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		return strings.Join(x.got, "|") == words
	})
}

func (x *queueWindow) queued() string {
	var out []string
	for _, q := range x.wb.Queue(x.id).Items {
		out = append(out, q.Text)
	}
	return strings.Join(out, "|")
}

// lacks fails when the window shows one of labels.
func (x *queueWindow) lacks(labels ...string) {
	x.t.Helper()
	for _, l := range labels {
		if x.tt.HasText(l) {
			x.t.Errorf("the window shows %q: %q", l, x.tt.Texts())
		}
	}
}

func (x *queueWindow) has(labels ...string) {
	x.t.Helper()
	for _, l := range labels {
		if !x.tt.HasText(l) {
			x.t.Errorf("the window lacks %q: %q", l, x.tt.Texts())
		}
	}
}

// Enter sends while the Agent is free, and queues while it works; the send
// area says which, and Stop stays beside it. The queue is moved, edited and
// removed from, while the composer keeps its next draft.
func TestQueueInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.has("发送")
	x.lacks("暂停队列", "排队（Enter）")
	x.send("一")
	x.received("一")
	x.has("排队（Enter）", "Enter 排队", "停止")
	x.lacks("发送")
	x.send("二")
	x.send("三")
	x.send("四")
	if x.queued() != "二|三|四" || draft(x.tt) != "" {
		t.Fatalf("queue = %q, draft %q", x.queued(), draft(x.tt))
	}
	x.has("待发 3 条", "二", "三", "四")
	if !hasTextLike(x.tt, "预计使用 "+fake.DefaultModel+" · Ask") {
		t.Errorf("the expected model does not show: %q", x.tt.Texts())
	}
	x.lacks("上移第 1 条待发消息", "下移第 3 条待发消息")

	x.click("上移第 3 条待发消息")
	x.click("下移第 1 条待发消息")
	if x.queued() != "四|二|三" {
		t.Errorf("queue = %q", x.queued())
	}
	x.click("移除第 2 条待发消息")
	if x.queued() != "四|三" {
		t.Errorf("queue = %q", x.queued())
	}

	x.click("给 假 Agent 发消息")
	x.tt.Type("下一份草稿")
	x.frame()
	x.click("编辑第 1 条待发消息")
	x.click("待发消息的内容")
	x.tt.Key(0, ui.KeyEnd)
	x.tt.Type("改过")
	x.frame()
	// Not sent meanwhile.
	x.ends <- struct{}{}
	x.until("the turn's end", func() bool { return !x.wb.Status(x.id).Running })
	x.has("正在编辑，编辑完成前不会发送")
	x.click("保存修改")
	x.received("一|四改过")
	if draft(x.tt) != "下一份草稿" || x.queued() != "三" {
		t.Errorf("draft %q, queue %q", draft(x.tt), x.queued())
	}
	x.lacks("保存修改")
	x.ends <- struct{}{}
	x.received("一|四改过|三")
	x.ends <- struct{}{}
	x.until("the end", func() bool { return !x.wb.Status(x.id).Running })
	x.frame()
	x.has("发送")
	x.lacks("暂停队列")
}

// An edit under way, and what another window made of its message, are not
// lost: neither by showing another session, nor by saving over a change.
func TestQueueEditIsKept(t *testing.T) {
	x := newQueueWindow(t)
	other, _ := x.wb.NewSession(x.wb.Workspaces()[0].ID, fake.Kind, "")
	x.wb.Rename(other.ID, "另一个会话")
	x.frame()
	x.send("一")
	x.received("一")
	x.send("二")
	x.click("编辑第 1 条待发消息")
	x.click("待发消息的内容")
	x.tt.Key(0, ui.KeyEnd)
	x.tt.Type("我改的")
	x.frame()
	x.lacks("编辑第 1 条待发消息")
	x.click("另一个会话")
	x.lacks("保存修改")
	x.click("排队的会话")
	q := x.wb.Queue(x.id).Items[0]
	if err := x.wb.EditQueued(x.id, q.ID, q.Version, workbench.Outgoing{Text: "别的窗口"}, nil); err != nil {
		t.Fatal(err)
	}
	x.frame()
	x.click("保存修改")
	if x.queued() != "别的窗口" || !hasTextLike(x.tt, "队列刚刚有变化") {
		t.Errorf("queue %q; the window shows %q", x.queued(), x.tt.Texts())
	}
	x.click("保存修改")
	if x.queued() != "二我改的" {
		t.Errorf("queue = %q", x.queued())
	}
}

// Stop pauses the queue and says so; the queue goes on when asked, and is
// cleared only once confirmed.
func TestPausedQueueInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.send("一")
	x.received("一")
	x.send("二")
	x.click("暂停队列")
	x.has("已暂停", "继续队列")
	x.click("继续队列")
	x.click("停止")
	x.until("the pause", func() bool { return x.tt.HasText("已暂停：你停止了 Agent") && !x.wb.Status(x.id).Running })
	// Behind the others, though nothing runs.
	x.has("排队（Enter）")
	x.send("三")
	if x.queued() != "二|三" {
		t.Errorf("queue = %q", x.queued())
	}
	x.click("继续队列")
	x.received("一|二")
	x.click("清空队列…")
	x.click("保留队列")
	if x.queued() != "三" {
		t.Errorf("queue = %q", x.queued())
	}
	x.click("清空队列…")
	x.click("确认清空")
	if x.queued() != "" {
		t.Errorf("queue = %q", x.queued())
	}
	x.lacks("确认清空", "清空队列…")
}

// A command is not queued: it stays in the composer, with the reason. One
// that resets the context asks for the queue to be cleared first.
func TestCommandWithAQueueInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.f.SetCommands([]agent.Command{{Name: "clear", Description: "从头来", Builtin: true, Handling: agent.ByReset}}, false)
	x.send("一")
	x.received("一")
	x.send("二")
	command := func() {
		t.Helper()
		x.click("给 假 Agent 发消息")
		x.tt.Type("/cle")
		x.until("the commands", func() bool { return x.tt.HasText("从头来") })
		x.tt.Key(0, ui.KeyEnter)
		x.frame()
		x.tt.Key(0, ui.KeyEnter)
		x.frame()
	}
	command()
	if !hasTextLike(x.tt, "命令不能排队") || x.count("移除命令 /clear") != 1 {
		t.Errorf("the window shows %q", x.tt.Texts())
	}
	x.click("停止")
	x.until("the pause", func() bool { return !x.wb.Status(x.id).Running })
	x.click("给 假 Agent 发消息")
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	if !hasTextLike(x.tt, "清空队列并执行命令") || x.queued() != "二" {
		t.Errorf("queue %q; the window shows %q", x.queued(), x.tt.Texts())
	}
	x.click("保留队列")
	if x.count("移除命令 /clear") != 1 || x.queued() != "二" {
		t.Errorf("queue %q; the window shows %q", x.queued(), x.tt.Texts())
	}
	x.click("给 假 Agent 发消息")
	x.tt.Key(0, ui.KeyEnter)
	x.frame()
	x.click("确认清空")
	x.until("the command", func() bool { return x.wb.Status(x.id).Running })
	if x.queued() != "" || x.count("移除命令 /clear") != 0 {
		t.Errorf("queue %q; the window shows %q", x.queued(), x.tt.Texts())
	}
}

// A new native session, after a resume that failed, asks for the queue to
// be cleared first: kept, both stay as they are.
func TestRecoverWithAQueueInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.send("一")
	x.received("一")
	x.send("二")
	x.click("停止")
	x.until("the pause", func() bool { return !x.wb.Status(x.id).Running })
	x.wb.RegisterAgent(x.f) // lets go of the native session
	x.f.FailResumes("lost")
	x.click("继续队列")
	x.until("the failed resume", func() bool { return x.tt.HasText("新开原生会话（不带引用）") })

	x.click("新开原生会话（不带引用）")
	if !hasTextLike(x.tt, "清空队列并新开原生会话") || x.queued() != "二" {
		t.Errorf("queue %q; the window shows %q", x.queued(), x.tt.Texts())
	}
	x.click("保留队列")
	if x.queued() != "二" || x.wb.Status(x.id).ResumeFailed == nil {
		t.Errorf("queue %q, status %+v", x.queued(), x.wb.Status(x.id))
	}
	x.lacks("确认清空")
	x.has("新开原生会话（不带引用）")

	x.click("新开原生会话并引用之前的内容（推荐）")
	x.click("确认清空")
	if x.queued() != "" || x.wb.Status(x.id).ResumeFailed != nil || len(x.wb.Drafts(x.id)) != 1 {
		t.Errorf("queue %q, status %+v, drafts %+v", x.queued(), x.wb.Status(x.id), x.wb.Drafts(x.id))
	}
	x.lacks("新开原生会话（不带引用）", "确认清空")
	x.received("一")
}

// A message that may not have arrived says so, and goes again only when
// the user asks.
func TestResendInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.f.FailSends(errors.New("broken pipe"))
	x.send("一")
	x.until("the unknown delivery", func() bool { return hasTextLike(x.tt, "发送结果未知") })
	x.f.FailSends(agent.Undelivered(errors.New("closed")))
	x.click("重新发送")
	x.until("the failed delivery", func() bool { return x.tt.HasText("Agent 没有收到这条消息。") })
	x.f.FailSends(nil)
	x.click("重新发送")
	x.received("一")
	x.lacks("重新发送")
	x.ends <- struct{}{}
	x.until("the end", func() bool { return !x.wb.Status(x.id).Running })
	x.lacks("重新发送", "Agent 没有收到这条消息。")
}

// The same in English.
func TestQueueInEnglish(t *testing.T) {
	inLocale(t, "en")
	x := newQueueWindow(t)
	for _, words := range []string{"one", "two"} {
		x.click("Message 假 Agent")
		x.tt.Type(words)
		x.tt.Key(0, ui.KeyEnter)
		x.frame()
	}
	x.received("one")
	x.has("1 message queued", "Queue (Enter)", "Enter queues", "Pause queue", "Clear queue…", "Edit queued message 1", "Remove queued message 1", "Stop")
	x.click("Stop")
	x.until("the pause", func() bool { return x.tt.HasText("Paused: you stopped the Agent") })
	x.click("Edit queued message 1")
	x.has("Save changes", "Discard changes", "Text of the queued message")
	x.click("Discard changes")
	x.click("Clear queue…")
	x.has("Clear them", "Keep them")
}
