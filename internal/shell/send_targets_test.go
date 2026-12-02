package shell_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// Selection mode starts with the last three turns chosen, tool calls not
// counting as turns; "Send to…" lists this session and the others, which
// a filter narrows by title or workspace, and no new-session entries.
func TestSendToTargets(t *testing.T) {
	respond := func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		emit(agent.ToolStarted{ToolID: "t", Name: "Bash", Input: []byte(`{"command":"ls"}`)})
		emit(agent.ToolFinished{ToolID: "t", Output: "ok"})
		emit(agent.ReplyDelta{ReplyID: "r", Text: "答：" + turn.Text})
		emit(agent.ReplyDone{ReplyID: "r"})
	}
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(respond)}})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	changes := make(chan struct{}, 1024)
	wb.Subscribe(func(workbench.Change) { changes <- struct{}{} })
	home, _ := wb.AddWorkspace(t.TempDir())
	away, _ := wb.AddWorkspace(t.TempDir())
	deploy, _ := wb.NewSession(home.ID, fake.Kind, "")
	wb.Rename(deploy.ID, "部署脚本")
	migrate, _ := wb.NewSession(away.ID, fake.Kind, "")
	wb.Rename(migrate.ID, "数据库迁移")
	src, _ := wb.NewSession(home.ID, fake.Kind, "") // the newest: open at start
	for _, q := range []string{"一", "二", "三", "四"} {
		wb.Send(src.ID, q)
		for wb.Status(src.ID).Running {
			<-changes
		}
	}
	tt := ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900)
	frame := func() {
		for i := 0; i < 3; i++ {
			tt.Frame()
			tt.Advance(time.Second)
		}
	}
	frame()
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v; the window shows %q", err, tt.Texts())
		}
		frame()
	}
	lists := func(want, not []string) {
		t.Helper()
		for _, s := range want {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("no %q in %q", s, tt.Texts())
			}
		}
		for _, s := range not {
			if _, ok := tt.Find(s); ok {
				t.Errorf("%q listed: %q", s, tt.Texts())
			}
		}
	}

	click("选择消息以引用或复制")
	// Four turns of user message, tool call and reply: #1–#12.
	if !tt.HasText("已选 #4–#12 · 9 条") {
		t.Errorf("not the last three turns: %q", tt.Texts())
	}
	click("发给…")
	lists([]string{"引用给本会话", "引用给 部署脚本", "引用给 数据库迁移", "引用给新会话"}, []string{"引用给 " + filepath.Base(home.Path) + " 的新 假 Agent 会话"})
	tt.Type("部署")
	frame()
	lists([]string{"引用给 部署脚本"}, []string{"引用给 数据库迁移"})
	for range "部署" {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type(filepath.Base(away.Path))
	frame()
	lists([]string{"引用给 数据库迁移"}, []string{"引用给 部署脚本"})
	tt.Type("不存在")
	frame()
	if !tt.HasText("没有匹配的会话") {
		t.Errorf("no word for no match: %q", tt.Texts())
	}
}
