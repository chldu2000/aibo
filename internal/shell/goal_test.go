package shell_test

import (
	"context"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func (x *queueWindow) goal() workbench.GoalState { return x.wb.Goal(x.id) }

// writeGoal sets a goal with the header's menu.
func (x *queueWindow) writeGoal(text string) {
	x.t.Helper()
	x.click(locales.SessionMore())
	if err := x.tt.ChooseMenuItem(locales.GoalMenu()); err != nil {
		x.t.Fatal(err)
	}
	x.frame()
	x.tt.Type(text)
	x.frame()
	x.click(locales.GoalSet())
}

// The goal is written under the header, and shows there with its state and
// what can be done; an Agent that pauses goals pauses for the queue and a
// stop, and resumes.
func TestGoalInTheWindow(t *testing.T) {
	x := newQueueWindow(t)
	x.lacks("设为目标")
	x.f.TakeGoals(agent.GoalSupport{Goals: true, Pauses: true})
	x.frame()
	x.writeGoal("测试全部通过")
	x.received(fake.GoalTurn)
	x.until("the goal showing", func() bool { return x.tt.HasText("目标进行中") })
	x.has("测试全部通过", "暂停目标", "清除目标", "停止")
	x.lacks("设为目标", "继续目标")

	x.send("插队")
	x.until("the hold", func() bool { return x.tt.HasText("目标在等待发消息") })
	x.click("停止")
	x.until("the stop", func() bool { return !x.wb.Status(x.id).Running })
	x.frame()
	x.has("目标已暂停", "继续目标", "清除目标")
	x.lacks("暂停目标")
	if x.queued() != "插队" {
		t.Errorf("queue = %q", x.queued())
	}
	// The queue goes first.
	x.click("继续目标")
	x.has(locales.ErrQueueWaiting())
	x.click("清除目标")
	x.until("the goal gone", func() bool { return x.goal().Goal == nil })
	x.frame()
	x.lacks("目标已暂停", "测试全部通过")
}

// An Agent that does not pause goals: the window says what a stop leaves, and
// offers to clear it once nothing runs. Reached, it is dismissed.
func TestGoalNotPausable(t *testing.T) {
	x := newQueueWindow(t)
	x.f.TakeGoals(agent.GoalSupport{Goals: true})
	x.f.SetCommands([]agent.Command{{Name: "goal", Handling: agent.ByGoal, Builtin: true}}, false)
	x.frame()
	x.writeGoal("全部通过")
	x.received("全部通过")
	x.f.TellGoal(&agent.Goal{Text: "全部通过", Status: agent.GoalActive, Checks: 2, Reason: "还差一个"})
	x.until("the goal showing", func() bool { return x.tt.HasText("目标进行中") })
	x.has("已检查 2 次，尚未达成", "Agent 上次检查：还差一个", locales.GoalStopKeeps())
	for _, l := range []string{"暂停目标", "继续目标", "清除目标"} {
		if exactly(x.tt, l) {
			t.Errorf("the window offers %q", l)
		}
	}
	x.click("停止")
	x.until("the stop", func() bool { return !x.wb.Status(x.id).Running })
	x.f.TellGoal(&agent.Goal{Text: "全部通过", Status: agent.GoalWaiting})
	x.until("the goal interrupted", func() bool { return x.tt.HasText("目标已中断") })
	x.has("清除目标", locales.GoalGoesOnNext())
	x.lacks("继续目标")

	x.f.TellGoal(&agent.Goal{Text: "全部通过", Status: agent.GoalReached})
	x.until("the goal reached", func() bool { return x.tt.HasText("目标已达成") })
	x.click("关闭目标")
	x.until("the goal gone", func() bool { return !x.tt.HasText("目标已达成") })
}

// A goal turned down comes back into its field, with why.
func TestGoalTurnedDown(t *testing.T) {
	x := newQueueWindow(t)
	x.f.TakeGoals(agent.GoalSupport{Goals: true, Pauses: true})
	x.f.FailGoals(errors.New("不行"))
	x.frame()
	x.writeGoal("做完")
	x.until("the reason", func() bool { return x.tt.HasText("不行") })
	x.has("设为目标")
	x.click("放弃填写")
	x.lacks("设为目标")
}

// listed is the fake with models to choose from.
type listed struct{ *fake.Agent }

func (listed) Models(context.Context) ([]agent.Model, error) {
	return []agent.Model{{ID: "big", Name: "Big"}, {ID: "small", Name: "Small"}}, nil
}

// While a turn runs, the model can be chosen where the Agent takes one then,
// and the control says when it is used; turned down, the one before shows.
func TestModelWhileRunning(t *testing.T) {
	ends := make(chan struct{})
	f := fake.New(func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, _ func(agent.Event)) {
		select {
		case <-ctx.Done():
		case <-ends:
		}
	})
	f.SetModelsWhileRunning(agent.ModelNextTurn)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{listed{f}}})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	ws, _ := wb.AddWorkspace(t.TempDir())
	s, _ := wb.NewSession(ws.ID, fake.Kind, "big")
	x := &queueWindow{slowStart: &slowStart{t: t, f: f, wb: wb, id: s.ID, tt: ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900), release: func() {}}}
	x.frame()
	x.until("the models", func() bool { return x.tt.HasText("Big") })
	x.lacks("下一轮使用")
	x.send("一")
	x.until("the turn", func() bool { return x.tt.HasText("下一轮使用") })

	f.FailModels(errors.New("没有这个模型"))
	x.click("模型：Big")
	x.click("使用模型 Small")
	x.until("the failure", func() bool { return hasTextLike(x.tt, "没有这个模型") })
	x.has("Big")
	if got, _ := wb.Session(s.ID); got.Model != "big" {
		t.Errorf("model = %q", got.Model)
	}
	f.FailModels(nil)
	x.click("模型：Big")
	x.click("使用模型 Small")
	x.until("the choice", func() bool { return x.tt.HasText("Small") })
	if got, _ := wb.Session(s.ID); got.Model != "small" {
		t.Errorf("model = %q", got.Model)
	}
	ends <- struct{}{}
	x.until("the turn's end", func() bool { return !x.tt.HasText("下一轮使用") })
}
