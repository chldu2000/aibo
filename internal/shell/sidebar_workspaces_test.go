package shell_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestSidebarWorkspaceReorder(t *testing.T) {
	tt, wb := workspaceOrderTester(t)
	assertWorkspaceHeaders(t, tt, "A", "B", "C")

	// A stationary press is a click. The folded header can still drag.
	x, y := workspaceControl(t, tt, locales.FoldWorkspace("C"))
	tt.Press(x, y)
	tt.Release(x, y)
	toX, toY := workspaceControl(t, tt, locales.FoldWorkspace("A"))
	x, y = workspaceControl(t, tt, locales.UnfoldWorkspace("C"))
	tt.Press(x, y)
	tt.Move(toX, toY)
	tt.Release(toX, toY)
	frame(tt)
	assertWorkspaceHeaders(t, tt, "C", "A", "B")
	workspaceControl(t, tt, locales.UnfoldWorkspace("C"))

	if err := tt.RightClick(locales.UnfoldWorkspace("C")); err != nil {
		t.Fatal(err)
	}
	assertDisabledWorkspaceMenuItem(t, tt, locales.MoveWorkspaceUp())
	if err := tt.ChooseMenuItem(locales.MoveWorkspaceDown()); err != nil {
		t.Fatal(err)
	}
	frame(tt)
	assertWorkspaceHeaders(t, tt, "A", "C", "B")

	// A downward drag goes after its target. Dragging from the plus
	// button does not create a session, but a stationary press does.
	x, y = workspaceControl(t, tt, locales.NewSessionIn("A"))
	toX, toY = workspaceControl(t, tt, locales.FoldWorkspace("B"))
	tt.Press(x, y)
	tt.Move(toX, toY)
	tt.Release(toX, toY)
	frame(tt)
	assertWorkspaceHeaders(t, tt, "C", "B", "A")
	if got := wb.Sessions(); len(got) != 0 {
		t.Fatalf("drag from the plus button made a session: %v", got)
	}
	x, y = workspaceControl(t, tt, locales.NewSessionIn("A"))
	tt.Press(x, y)
	tt.Release(x, y)
	frame(tt)
	if got := wb.Sessions(); len(got) != 1 || got[0].WorkspaceID != wb.Workspaces()[2].ID {
		t.Fatalf("click on the plus button should create one session in A: %v", got)
	}

	// The focused title exposes the same menu by keyboard.
	label := locales.FoldWorkspace("A")
	for range 32 {
		if tt.Focused(label) {
			break
		}
		tt.Key(0, ui.KeyTab)
	}
	if !tt.Focused(label) {
		t.Fatalf("Tab did not focus %q", label)
	}
	tt.Key(ui.Shift, ui.KeyF10)
	assertDisabledWorkspaceMenuItem(t, tt, locales.MoveWorkspaceDown())
	if err := tt.ChooseMenuItem(locales.MoveWorkspaceUp()); err != nil {
		t.Fatal(err)
	}
	frame(tt)
	assertWorkspaceHeaders(t, tt, "C", "A", "B")
}

func TestSidebarWorkspaceDragEscape(t *testing.T) {
	tt, _ := workspaceOrderTester(t)
	x, y := workspaceControl(t, tt, locales.FoldWorkspace("C"))
	toX, toY := workspaceControl(t, tt, locales.FoldWorkspace("A"))
	tt.Press(x, y)
	tt.Move(toX, toY)
	tt.Key(0, ui.KeyEscape)
	tt.Release(toX, toY)
	frame(tt)
	assertWorkspaceHeaders(t, tt, "A", "B", "C")
	workspaceControl(t, tt, locales.FoldWorkspace("C"))
}

func workspaceOrderTester(t *testing.T) (*ui.Tester, *workbench.Workbench) {
	t.Helper()
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(nil)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	root := t.TempDir()
	for _, name := range []string{"C", "B", "A"} {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := wb.AddWorkspace(path); err != nil {
			t.Fatal(err)
		}
	}
	tt := ui.NewTester(shell.New(wb, shell.Options{}).View, 1100, 900)
	frame(tt)
	return tt, wb
}

func workspaceControl(t *testing.T, tt *ui.Tester, label string) (float32, float32) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing control %q", label)
	}
	return r.X + r.W/2, r.Y + r.H/2
}

func assertWorkspaceHeaders(t *testing.T, tt *ui.Tester, order ...string) {
	t.Helper()
	var last float32
	for _, name := range order {
		r, ok := tt.Find(locales.FoldWorkspace(name))
		if !ok {
			r, ok = tt.Find(locales.UnfoldWorkspace(name))
		}
		if !ok || r.Y <= last {
			t.Fatalf("workspace %q at y=%v (found %t) should follow y=%v in %v", name, r.Y, ok, last, order)
		}
		last = r.Y
	}
}

func assertDisabledWorkspaceMenuItem(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if menu := tt.Menu(); !slices.Contains(menu, label) {
		t.Fatalf("workspace menu %q lacks %q", menu, label)
	}
	if err := tt.ChooseMenuItem(label); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("workspace menu item %q should be disabled: %v", label, err)
	}
}
