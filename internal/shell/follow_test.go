package shell_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Scrolled up from the end, the messages show a button back to it,
// marked once more came below; it and ⌘↓ go back there.
func TestJumpToEnd(t *testing.T) {
	respond := func(ctx context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
		emit(agent.ReplyDone{ReplyID: "r", Text: "回复：" + turn.Text})
	}
	f := fake.New(respond)
	f.SetCommands([]agent.Command{{Name: "review", Description: "Review the diff"}}, false)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	changes := make(chan struct{}, 1024)
	wb.Subscribe(func(workbench.Change) {
		select {
		case changes <- struct{}{}:
		default:
		}
	})
	ws, _ := wb.AddWorkspace(t.TempDir())
	x, _ := wb.NewSession(ws.ID, fake.Kind, "")
	send := func(text string) {
		wb.Send(x.ID, text)
		for wb.Status(x.ID).Running {
			<-changes
		}
	}
	for i := 1; i <= 20; i++ {
		send(fmt.Sprintf("消息 %d", i))
	}

	tt := ui.NewTester(shell.New(wb, shell.Options{}).View, 1000, 800)
	frame(tt)
	jump, fresh := keyed(locales.JumpToEnd(), "↓"), keyed(locales.NewBelow(), "↓")
	none := func(when string) {
		t.Helper()
		if tt.HasText(jump) || tt.HasText(fresh) {
			t.Errorf("%s, the button shows: %q", when, tt.Texts())
		}
	}
	shows := func(label, when string) {
		t.Helper()
		if !tt.HasText(label) {
			t.Errorf("%s, no %q: %q", when, label, tt.Texts())
		}
	}
	none("at the end")

	tt.Scroll(600, 400, 0, -600)
	frame(tt)
	shows(jump, "scrolled up")
	if tt.HasText("回复：消息 20") {
		t.Fatalf("did not scroll: %q", tt.Texts())
	}

	send("消息 21")
	frame(tt)
	shows(fresh, "after a reply came below")

	click(t, tt, fresh)
	frame(tt)
	none("back at the end")
	shows("回复：消息 21", "back at the end")

	// ⌘↓, the focus out of the composer.
	tt.Scroll(600, 400, 0, -600)
	frame(tt)
	shows(jump, "scrolled up again")
	tt.Key(ui.Cmd, ui.KeyDown)
	frame(tt)
	none("after ⌘↓")

	// In the composer, ⌘↓ moves the caret, and stays there.
	click(t, tt, locales.MessageAgent("假 Agent"))
	tt.Scroll(600, 400, 0, -600)
	frame(tt)
	tt.Key(ui.Cmd, ui.KeyDown)
	frame(tt)
	shows(jump, "after ⌘↓ in the composer")

	// It is on the composer's right edge, however wide the window, the
	// field a little in from the card's.
	aligned := func(when string) {
		t.Helper()
		frame(tt)
		b, ok := tt.Find(jump)
		field, found := tt.Find(locales.MessageAgent("假 Agent"))
		if !ok || !found {
			t.Fatalf("%s, no button or composer: %q", when, tt.Texts())
		}
		if d := b.X + b.W - (field.X + field.W); d < 0 || d > 20 {
			t.Errorf("%s, the button ends at %v, the composer's field at %v", when, b.X+b.W, field.X+field.W)
		}
		if b.Y+b.H > field.Y {
			t.Errorf("%s, the button (to y=%v) is over the composer (from y=%v)", when, b.Y+b.H, field.Y)
		}
	}
	aligned("at 1000")
	tt.SetSize(1800, 800)
	aligned("wide")
	click(t, tt, locales.SessionDetails())
	aligned("beside the details")

	// The @ panel opens over its place, and hides it meanwhile.
	click(t, tt, locales.MessageAgent("假 Agent"))
	tt.Type("@")
	frame(tt)
	if !tt.HasText(locales.MentionPanel()) {
		t.Fatalf("no @ panel: %q", tt.Texts())
	}
	none("under the @ panel")
	tt.Key(0, ui.KeyEscape)
	frame(tt)
	shows(jump, "the @ panel closed")

	// So does the / panel.
	tt.Key(0, ui.KeyBackspace)
	tt.Type("/")
	frame(tt)
	none("under the / panel")
	tt.Key(0, ui.KeyEscape)
	frame(tt)
	shows(jump, "the / panel closed")
}
