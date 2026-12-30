package shell_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// An Agent's protocol is on its card, and chosen in its form.
func TestProtocolInSettings(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command, _ := json.Marshal(exe)
	if err := os.WriteFile(filepath.Join(dir, "agents.json"), []byte(`[{"id":"opencode","removed":true},{"id":"cursor","removed":true},{"id":"mine","name":"Mine","command":`+string(command)+`}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := agents.Open(dir, agents.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, err := workbench.Open(workbench.Options{DataDir: dir, Agents: r.Agents(), Ready: r.Ready})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tt := ui.NewTester(shell.New(w, shell.Options{Agents: r}).View, 1100, 900)
	frame := func() {
		for range 3 {
			tt.Frame()
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		frame()
	}
	until := func(label string) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !tt.HasText(label) {
			if time.Now().After(deadline) {
				t.Fatalf("missing %q: %q", label, tt.Texts())
			}
			time.Sleep(5 * time.Millisecond)
			frame()
		}
	}
	frame()
	tt.Key(ui.Cmd, ui.KeyComma)
	frame()
	click("Agent")
	until("协议：仅 ACP v1（默认） · 尚未连接")
	click("编辑 Mine")
	until("协议版本")
	click("保存") // left alone, it stays unset
	until("协议：仅 ACP v1（默认） · 尚未连接")
	if c, _ := r.ACPConfig("mine"); c.Protocol != "" {
		t.Errorf("saved as %q", c.Protocol)
	}
	click("编辑 Mine")
	click("仅 ACP v1（默认）") // the select, by what it shows
	click("自动（先 v2，再 v1）")
	click("保存")
	until("协议：自动（先 v2，再 v1） · 尚未连接")
	if c, _ := r.ACPConfig("mine"); c.Protocol != agents.PolicyAuto {
		t.Errorf("saved as %q", c.Protocol)
	}
}

// An Agent that takes messages in its own time is offered them as that, never
// as steering.
func TestAppendInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.f.SetInputs(map[agent.InputKind]agent.InputSupport{agent.InputText: {WhileRunning: true, Acknowledged: true}})
	x.send("一")
	x.received("一")
	x.until("the turn to take messages", func() bool { return x.wb.CanSteer(x.id, workbench.Outgoing{}) == nil })
	x.frame()
	x.has("排队（Enter）", "追加消息（"+cmdEnter+"）", "Enter 排队 · "+cmdEnter+" 追加消息，由 Agent 决定处理时机")
	x.lacks("插话（" + cmdEnter + "）")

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
	x.has("正在递交，由 Agent 决定处理时机")
	x.lacks("移除第 1 条待发消息")
	h.emit(agent.SteerFailed{InputID: h.id, Err: agent.Undelivered(agent.ErrInputDropped)})
	x.until("the failure", func() bool { return x.tt.HasText("追加没有成功：Agent 没有接收") })
	x.has("Agent 丢弃了这条消息，没有接收。", "把第 1 条待发消息转为排队")
	x.click("重新追加第 1 条待发消息")
	h = <-got
	h.emit(agent.SteerFailed{InputID: h.id, Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
	x.until("the refusal", func() bool { return x.tt.HasText("消息递交时 Agent 已经停止工作。") })
	x.click("重新追加第 1 条待发消息")
	h = <-got
	h.emit(agent.Delivered{TurnID: h.id, By: agent.ByResponse})
	x.until("it to be taken", func() bool { return x.queued() == "" && x.tt.HasText("追加消息") })
	x.lacks("插话")
	if ms, err := x.wb.Messages(x.id); err != nil || len(ms) != 2 || !ms[1].Appended || ms[1].Kind != model.UserMessage {
		t.Errorf("messages = %+v, %v", ms, err)
	}
}
