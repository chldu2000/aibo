package shell_test

import (
	"context"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// second is another Agent, to ask on the side.
type second struct{ *fake.Agent }

func (second) Kind() agent.Kind { return "second" }
func (second) Name() string     { return "另一个 Agent" }

// newBranchWindow opens a window on a session whose Agent answers at once,
// with the turns said. can is whether the Agent forks and is held to
// reading; the second Agent always is.
func newBranchWindow(t *testing.T, can bool, said ...string) *slowStart {
	t.Helper()
	respond := func(_ context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		// The words come after the references' briefs.
		lines := strings.Split(strings.TrimSpace(turn.Text), "\n")
		emit(agent.ReplyDone{ReplyID: "r", Text: "答：" + lines[len(lines)-1]})
	}
	f, other := fake.New(respond), second{fake.New(respond)}
	f.Branch(can)
	other.Branch(true)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f, other}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "")
	wb.Rename(s.ID, "主会话")
	x := &slowStart{t: t, f: f, wb: wb, id: s.ID, release: func() {}}
	x.tt = ui.NewTester(shell.New(wb, shell.Options{}).View, 1500, 900)
	for _, words := range said {
		if err := wb.Send(s.ID, words); err != nil {
			t.Fatal(err)
		}
		x.until("the answer", func() bool { return !wb.Status(s.ID).Running })
	}
	x.frame()
	return x
}

func (x *slowStart) hover(text string) {
	x.t.Helper()
	r, ok := x.tt.Find(text)
	if !ok {
		x.t.Fatalf("no %q: %q", text, x.tt.Texts())
	}
	x.tt.Move(r.X+4, r.Y+r.H/2)
	x.frame()
}

// shows fails unless the window shows all of these, as a part of a text.
func (x *slowStart) shows(parts ...string) {
	x.t.Helper()
	for _, p := range parts {
		if !hasTextLike(x.tt, p) {
			x.t.Errorf("the window lacks %q: %q", p, x.tt.Texts())
		}
	}
}

// choose chooses the session's menu item.
func (x *slowStart) choose(item string) {
	x.t.Helper()
	x.click("会话的更多操作")
	if err := x.tt.ChooseMenuItem(item); err != nil {
		x.t.Fatal(err)
	}
	x.frame()
}

func (x *slowStart) side() model.Session {
	x.t.Helper()
	all := x.wb.Sides(x.id)
	if len(all) != 1 {
		x.t.Fatalf("%d side conversations", len(all))
	}
	return all[0]
}

// The form says who gets which messages before anything is sent.
func TestAskAsideForm(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二")
	x.hover("答：一")
	x.click("旁问，截止到 #2")
	x.shows("假 Agent 会收到 #1–#2 的快照（2 条）", "截止到 #2，之后的消息不包括在内。", "旁问只能读")
	x.click("改用整个会话")
	x.shows("#1–#4 的快照（4 条）")
	if len(x.wb.Sides(x.id)) != 0 {
		t.Error("asked already")
	}
}

// The answer and the next question stay beside the session, and only the
// user brings them back.
func TestAsideStaysAside(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二")
	x.hover("答：一")
	x.click("旁问，截止到 #2")
	x.click("旁问的问题")
	x.tt.Type("为什么")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the answer", func() bool { return x.tt.HasText("答：为什么") })
	y := x.side()
	if !y.ReadOnly || y.Origin.Seq != 2 {
		t.Errorf("side = %+v, %+v", y, y.Origin)
	}
	x.shows("假 Agent · 只读 · 上下文截止到 #2")

	// The next is typed at once.
	x.tt.Type("然后呢")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the next answer", func() bool { return x.tt.HasText("答：然后呢") && !x.wb.Status(y.ID).Running })
	if ms, _ := x.wb.Messages(x.id); len(ms) != 4 || len(x.wb.Drafts(x.id)) != 0 {
		t.Errorf("it reached the session: %+v", ms)
	}

	x.click("引用回主会话")
	ds := x.wb.Drafts(x.id)
	if len(ds) != 1 || ds[0].SourceID != y.ID || ds[0].Count != 4 {
		t.Fatalf("drafts = %+v", ds)
	}
	x.click("已放入主会话输入框") // nothing more to give
	if len(x.wb.Drafts(x.id)) != 1 {
		t.Error("referenced twice")
	}

	x.click("保存为会话")
	if len(x.wb.Sides(x.id)) != 0 || len(x.wb.Sessions()) != 2 {
		t.Errorf("not saved: %+v", x.wb.Sessions())
	}
	x.shows("来自对「主会话」的旁问，上下文截止到 #2。")
	if !x.tt.HasText("给 假 Agent 发消息") {
		t.Errorf("not open: %q", x.tt.Texts())
	}
}

// The session's own Agent cannot be held to reading: the form says so, and
// asks the other one, which it names.
func TestAskAnotherAgentAside(t *testing.T) {
	x := newBranchWindow(t, false, "一")
	x.choose("旁问这个会话…")
	x.shows("假 Agent 不能保证只读，所以不能用来旁问。", "另一个 Agent 会收到 #1–#2 的快照（2 条）")
	x.click("旁问的问题")
	x.tt.Type("为什么")
	x.frame()
	x.click("发送旁问")
	x.until("the answer", func() bool { return x.tt.HasText("答：为什么") })
	if y := x.side(); y.Agent != "second" || !y.ReadOnly {
		t.Errorf("side = %+v", y)
	}
	x.click("丢弃")
	if len(x.wb.Sides(x.id)) != 0 || x.tt.HasText("答：为什么") || !x.tt.HasText("发送旁问") {
		t.Errorf("not gone: %q", x.tt.Texts())
	}
}

// With no Agent that can be held to reading, there is no form.
func TestNoAsideWithoutReadOnly(t *testing.T) {
	x := newQueueWindow(t)
	x.choose("旁问这个会话…")
	x.has("没有能保证只读的 Agent，暂时不能旁问。")
	x.lacks("发送旁问", "旁问的问题")
}

// The chosen messages are asked about, and choosing is over.
func TestAskAsideAboutChosen(t *testing.T) {
	x := newBranchWindow(t, true, "一")
	x.click("选择消息以引用或复制")
	x.click("旁问所选内容")
	x.shows("会收到 #1–#2 的快照（2 条）")
	if !x.tt.HasText("给 假 Agent 发消息") {
		t.Errorf("still choosing: %q", x.tt.Texts())
	}
}

// The same in English.
func TestAsideInEnglish(t *testing.T) {
	inLocale(t, "en")
	x := newBranchWindow(t, true, "one")
	x.hover("答：one")
	x.click("Ask on the side, up to #2")
	x.shows("gets a snapshot of #1–#2 (2 messages)", "Later messages are not included.")
	x.click("Your side question")
	x.tt.Type("why")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the answer", func() bool { return x.tt.HasText("答：why") })
	x.shows("read-only · context up to #2")
	for _, label := range []string{"Reference in session", "Save as session", "Discard", "Ask 假 Agent a follow-up"} {
		if !x.tt.HasText(label) {
			t.Errorf("no %q: %q", label, x.tt.Texts())
		}
	}
	if strings.Contains(strings.Join(x.tt.Texts(), ""), "旁问") {
		t.Errorf("not all English: %q", x.tt.Texts())
	}
}
