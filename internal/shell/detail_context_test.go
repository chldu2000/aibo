package shell_test

import (
	"context"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestDetailsContextUsage(t *testing.T) {
	for _, tt := range []struct {
		name  string
		usage agent.ContextUsage
		text  string
	}{
		{"with window", agent.ContextUsage{Used: 42100, Size: 200000}, "42.1k / 200k（21%）"},
		{"used only", agent.ContextUsage{Used: 42100}, "42.1k"},
		{"unknown", agent.ContextUsage{}, "未知"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := fake.New(func(_ context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
				if tt.usage.Used > 0 {
					emit(tt.usage)
				}
			})
			opts := workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f}}
			wb, err := workbench.Open(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer wb.Close()
			ws, err := wb.AddWorkspace(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			x, err := wb.NewSession(ws.ID, fake.Kind, "")
			if err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{}, 1)
			unsub := wb.Subscribe(func(c workbench.Change) {
				if c.SessionID == x.ID && !wb.Status(x.ID).Running {
					select {
					case ended <- struct{}{}:
					default:
					}
				}
			})
			if err := wb.Send(x.ID, "Hello"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("turn did not end")
			}
			unsub()
			wb.Close()

			wb, err = workbench.Open(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer wb.Close()
			sh := shell.New(wb, shell.Options{})
			defer sh.Close()
			sh.Open(x.ID)
			tester := ui.NewTester(sh.View, 1100, 900)
			frame(tester)
			click(t, tester, locales.SessionDetails())
			if !tester.HasText(locales.ProcessIdle()) || !tester.HasText(locales.DetailContext()) || !tester.HasText(tt.text) {
				t.Fatalf("details lack idle process or context %q: %q", tt.text, tester.Texts())
			}
			bar, ok := tester.AccessByRole(ui.RoleProgress, locales.ContextUsageProgress())
			if want := tt.usage.Size > 0; ok != want {
				t.Fatalf("progress bar present = %v, want %v", ok, want)
			}
			if ok && (bar.Now != 0.2105 || bar.Bounds.H != 3 || bar.Bounds.W <= 0) {
				t.Errorf("context progress = %+v", bar)
			}
		})
	}
}
