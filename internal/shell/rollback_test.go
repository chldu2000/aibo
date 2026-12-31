package shell_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// back opens the dialog on the message text, and waits for its preview.
func (x *slowStart) back(text, action, shown string) {
	x.t.Helper()
	x.hover(text)
	x.click(action)
	x.until("the preview", func() bool { return hasTextLike(x.tt, shown) })
}

// newRewindWindow is a branch window whose Agent keeps one file of the
// workspace, which was empty at every checkpoint.
func newRewindWindow(t *testing.T, said ...string) (*slowStart, string, *error) {
	t.Helper()
	x := newBranchWindow(t, true)
	path, fail := filepath.Join(x.wb.Workspaces()[0].Path, "notes.txt"), new(error)
	x.f.RewindWith(func(_ string, dry bool) (agent.FileRewind, error) {
		var r agent.FileRewind
		if b, _ := os.ReadFile(path); len(b) > 0 {
			r = agent.FileRewind{Files: []string{path}, Deletions: 1}
		}
		if dry {
			return r, nil
		}
		if *fail != nil {
			return agent.FileRewind{}, *fail
		}
		return r, os.WriteFile(path, nil, 0o644)
	})
	for _, words := range said {
		if err := x.wb.Send(x.id, words); err != nil {
			t.Fatal(err)
		}
		x.until("the answer", func() bool { return !x.wb.Status(x.id).Running })
	}
	x.write(path, "text")
	x.frame()
	return x, path, fail
}

func (x *slowStart) write(path, text string) {
	x.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		x.t.Fatal(err)
	}
}

// Going back tells which turns leave, asks, and leaves a line in the session.
// Without a checkpoint nothing offers to restore files.
func TestRollbackInTheWindow(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二", "三")
	x.back("二", "回退到这条消息之前 #3", "以下 2 轮")
	x.shows("#3 二 · 2 条消息", "#5 三 · 2 条消息", "建议先分叉", "文件会保持现在的样子。")
	if hasTextLike(x.tt, "个文件（") {
		t.Errorf("it offers to restore files: %q", x.tt.Texts())
	}
	if len(x.wb.Markers(x.id)) != 0 {
		t.Fatal("it went back before being told to")
	}
	x.click("取消")
	if hasTextLike(x.tt, "以下 2 轮") || len(x.wb.Markers(x.id)) != 0 {
		t.Error("not canceled")
	}

	x.back("二", "回退到这条消息之前 #3", "以下 2 轮")
	x.click("原地回退")
	x.until("the marker", func() bool { return hasTextLike(x.tt, "#3–#6 不再在上下文中") })
	x.until("the dialog to close", func() bool { return !hasTextLike(x.tt, "以下 2 轮") })
	x.shows("答：三") // still there
	x.hover("二")
	if _, ok := x.tt.Find("回退到这条消息之前 #3：这个轮次已被回退，不在上下文中。"); !ok {
		t.Errorf("it can go back again: %q", x.tt.Texts())
	}
}

// The fork comes first, and leaves the session as it is.
func TestRollbackOffersAFork(t *testing.T) {
	x := newBranchWindow(t, true, "一", "二")
	x.back("二", "回退到这条消息之前 #3", "以下 1 轮")
	x.click("分叉到新会话")
	if x.forked().ID == "" || draft(x.tt) != "二" || len(x.wb.Markers(x.id)) != 0 {
		t.Errorf("draft %q, markers %+v", draft(x.tt), x.wb.Markers(x.id))
	}

	// A session's own window has no composer to put the message in.
	x = newBranchWindow(t, true, "一", "二")
	shown := ""
	x.tt = ui.NewTester(shell.New(x.wb, shell.Options{Only: x.id, ShowInMain: func(id string, _, _ int) { shown = id }}).View, 1100, 900)
	x.frame()
	x.back("二", "回退到这条消息之前 #3", "以下 1 轮")
	x.click("分叉到新会话")
	if y := x.forked(); shown != y.ID || y.Origin.Seq != 2 {
		t.Errorf("shown %q, fork %+v", shown, y)
	}
}

// Files are restored only when chosen, after a preview that still holds.
func TestRestoreFilesInTheWindow(t *testing.T) {
	x, path, _ := newRewindWindow(t, "一")
	x.back("一", "回退到这条消息之前 #1", "以下 1 轮")
	x.shows("notes.txt（之后可能改过）", "恢复会覆盖这些修改", "只能恢复 Agent 用自己的编辑工具改过的文件")
	x.click("恢复 1 个文件（+0 −1）")

	x.write(path, "other text")
	x.click("原地回退")
	x.until("a new preview", func() bool {
		return hasTextLike(x.tt, "预览之后，会话或文件有变化") && hasTextLike(x.tt, "以下 1 轮")
	})
	if b, _ := os.ReadFile(path); string(b) != "other text" || len(x.wb.Markers(x.id)) != 0 {
		t.Fatalf("something was done: %q", b)
	}

	// The files are to be chosen again.
	x.click("恢复 1 个文件（+0 −1）")
	x.click("原地回退")
	x.until("the markers", func() bool { return len(x.wb.Markers(x.id)) == 2 && !x.wb.Status(x.id).Running })
	x.until("their lines", func() bool { return hasTextLike(x.tt, "文件已恢复到 #1 之前（1 个）") })
	x.shows("#1–#2 不再在上下文中")
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Errorf("the file holds %q", b)
	}
}

// One part failing is told apart from the other.
func TestRollbackResultInTheWindow(t *testing.T) {
	x, path, fail := newRewindWindow(t, "一", "二")
	*fail = errors.New("timeout")
	x.back("二", "回退到这条消息之前 #3", "以下 1 轮")
	x.click("恢复 1 个文件（+0 −1）")
	x.click("原地回退")
	x.until("the result", func() bool { return hasTextLike(x.tt, "无法确认文件是否已恢复") })
	x.shows("timeout", "所以没有回退上下文", "不会自动发送", "结果未知")
	x.click("确定")

	*fail = nil
	x.write(path, "text")
	x.back("二", "回退到这条消息之前 #3", "以下 1 轮")
	x.click("恢复 1 个文件（+0 −1）")
	x.f.FailResumes("gone")
	x.click("原地回退")
	x.until("the result", func() bool { return hasTextLike(x.tt, "已恢复 1 个文件") })
	x.shows("上下文没有回退", "gone")
	for _, mk := range x.wb.Markers(x.id) {
		if mk.Kind == model.RolledBack {
			t.Error("the context is marked as gone back")
		}
	}
}

// What keeps the session from going back is said, and nothing can be
// confirmed; the fork still can.
func TestRollbackBlocked(t *testing.T) {
	x := newBranchWindow(t, true, "一")
	x.release = x.f.HoldSends()
	defer func() { x.release() }()
	if err := x.wb.SendMessageAsync(x.id, workbench.Outgoing{Text: "二"}, nil); err != nil {
		t.Fatal(err)
	}
	x.frame()
	x.back("一", "回退到这条消息之前 #1", "现在不能原地回退")
	if err := x.tt.Click("原地回退"); err == nil {
		x.frame()
	}
	if len(x.wb.Markers(x.id)) != 0 || !hasTextLike(x.tt, "现在不能原地回退") {
		t.Error("it went back while a turn runs")
	}
	if _, ok := x.tt.Find("分叉到新会话"); !ok {
		t.Error("no fork is offered")
	}
}

func TestRollbackInEnglish(t *testing.T) {
	inLocale(t, "en")
	x, _, _ := newRewindWindow(t, "one", "two")
	x.back("two", "Go back to before this message #3", "takes 1 turn out")
	x.shows("Consider a fork first", "#3 two · 2 messages", "notes.txt (may have changed since)")
	x.click("Restore 1 file (+0 −1)")
	x.click("Go back in this session")
	x.until("the markers", func() bool { return hasTextLike(x.tt, "#3–#4 are no longer in it") })
	x.shows("Files restored to before #3 (1)")
}
