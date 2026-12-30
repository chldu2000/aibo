package shell_test

import (
	"testing"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/egoist/mygo/ui"
)

// forked is the session made from the window's.
func (x *slowStart) forked() model.Session {
	x.t.Helper()
	for _, s := range x.wb.Sessions() {
		if s.Origin != nil && s.Origin.SessionID == x.id {
			return s
		}
	}
	x.t.Fatalf("no fork: %+v", x.wb.Sessions())
	return model.Session{}
}

// A fork opens with the messages up to the turn, and says where it is from
// and that the files are shared; the details lead back.
func TestForkInTheWindow(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二")
	x.hover("答：一")
	x.click("从这里分叉 #2")
	y := x.forked()
	if ms, _ := x.wb.Messages(y.ID); len(ms) != 2 || y.Title != "主会话（分叉）" {
		t.Errorf("fork %q = %+v", y.Title, ms)
	}
	x.shows("从「主会话」的 #2 之后分叉。", "彼此能看到对方对文件的改动")
	if x.tt.HasText("答：二") {
		t.Errorf("it shows what came after: %q", x.tt.Texts())
	}
	x.click("会话详情")
	x.click("查看来源会话")
	if !x.tt.HasText("答：二") {
		t.Errorf("not back: %q", x.tt.Texts())
	}
}

// Edited and sent again, a message is in the composer of a session from
// before it; the first one's is empty.
func TestEditResendInTheWindow(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二")
	x.hover("二")
	x.click("编辑后重发 #3")
	y := x.forked()
	if ms, _ := x.wb.Messages(y.ID); len(ms) != 2 || draft(x.tt) != "二" {
		t.Errorf("%+v, draft %q", ms, draft(x.tt))
	}
	x.tt.Type("改")
	x.tt.Key(0, ui.KeyEnter)
	x.until("the answer", func() bool { return x.tt.HasText("答：二改") })
	if ms, _ := x.wb.Messages(x.id); len(ms) != 4 {
		t.Errorf("the original has %+v", ms)
	}

	x = newBranchWindow(t, true, "一")
	x.hover("一")
	x.click("编辑后重发 #1")
	if ms, _ := x.wb.Messages(x.forked().ID); len(ms) != 0 || draft(x.tt) != "一" {
		t.Errorf("%+v, draft %q", ms, draft(x.tt))
	}
	x.shows("从「主会话」的开头分叉，上下文为空。")
}

// What the Agent cannot do says why, and does nothing.
func TestForkUnavailable(t *testing.T) {
	x := newBranchWindow(t, false, "一", "二")
	x.hover("答：一")
	why := "：这个 Agent 不支持在指定轮次处分叉会话。"
	x.click("从这里分叉 #2" + why)
	x.hover("二")
	x.click("编辑后重发 #3" + why)
	if n := len(x.wb.Sessions()); n != 1 {
		t.Errorf("%d sessions", n)
	}
}

// A session's own window leaves the fork to the main one, and does not
// offer to edit, which needs that window's composer.
func TestForkFromItsOwnWindow(t *testing.T) {
	x := newBranchWindow(t, true, "一")
	shown := ""
	x.tt = ui.NewTester(shell.New(x.wb, shell.Options{Only: x.id, ShowInMain: func(id string, _, _ int) { shown = id }}).View, 1100, 900)
	x.frame()
	x.hover("一")
	if _, ok := x.tt.Find("编辑后重发 #1"); ok {
		t.Error("it offers to edit")
	}
	x.hover("答：一")
	x.click("从这里分叉 #2")
	if y := x.forked(); shown != y.ID {
		t.Errorf("the main window shows %q", shown)
	}
}
