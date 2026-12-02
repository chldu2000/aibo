package shell_test

import (
	"image/color"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestSidebarDragPinnedSession(t *testing.T) {
	tt, otherHeader := pinnedSessionTester(t)
	accent := color.RGBA{R: 219, G: 39, B: 119, A: 255}
	tt.SetPreferences(ui.Preferences{Accent: ui.RGBA(accent.R, accent.G, accent.B, 1)})
	assertSessionRowOrder(t, tt, "Pin A", "Pin B", "Pin C", "Regular", "Other pin")

	beginDrag := func(from, onto string) (float32, float32) {
		t.Helper()
		r := findSessionRow(t, tt, from)
		target := findSessionRow(t, tt, onto)
		// Offset the drag preview from the target so the line is visible.
		x, y := target.X+target.W/4, target.Y+target.H/2
		tt.Press(r.X+r.W/2, r.Y+r.H/2)
		tt.Move(x, y)
		return x, y
	}
	drop := func(from, onto string) {
		t.Helper()
		x, y := beginDrag(from, onto)
		tt.Release(x, y)
		frame(tt)
	}
	assertLine := func(target string, want bool) {
		t.Helper()
		r := findSessionRow(t, tt, target)
		img := tt.Image()
		// Look for a horizontal strip of the accent in the target's
		// row, allowing for padding around its label.
		var shown bool
		for y := int(r.Y) - 8; y < int(r.Y+r.H)+8 && !shown; y++ {
			run := 0
			for x := 10; x < 240 && !shown; x++ {
				if img.RGBAAt(x, y) != accent {
					run = 0
					continue
				}
				run++
				shown = run >= 44
			}
		}
		if shown != want {
			t.Errorf("insertion line at %q shown = %t, want %t", target, shown, want)
		}
	}
	x, y := beginDrag("Pin C", "Pin A")
	assertLine("Pin A", true)
	tt.Release(x, y)
	frame(tt)
	assertSessionRowOrder(t, tt, "Pin C", "Pin A", "Pin B", "Regular", "Other pin")
	for _, target := range []string{"Regular", "Other pin", otherHeader} {
		x, y := beginDrag("Pin A", target)
		assertLine(target, false)
		tt.Release(x, y)
		frame(tt)
		assertSessionRowOrder(t, tt, "Pin C", "Pin A", "Pin B", "Regular", "Other pin")
	}
	drop("Regular", "Pin C")
	assertSessionRowOrder(t, tt, "Pin C", "Pin A", "Pin B", "Regular", "Other pin")

	x, y = beginDrag("Pin C", "Pin B")
	tt.Key(0, ui.KeyEscape)
	tt.Release(x, y)
	frame(tt)
	assertSessionRowOrder(t, tt, "Pin C", "Pin A", "Pin B", "Regular", "Other pin")

	drop("Pin C", "Pin B")
	assertSessionRowOrder(t, tt, "Pin A", "Pin B", "Pin C", "Regular", "Other pin")

	r := findSessionRow(t, tt, "Pin C")
	x, y = r.X+r.W/2, r.Y+r.H/2
	tt.Press(x, y)
	tt.Release(x, y)
	frame(tt)
	more, ok := tt.Find(locales.SessionMore())
	if !ok {
		t.Fatal("missing session header")
	}
	for _, item := range tt.AccessAll() {
		if item.Name == "Pin C" && item.Bounds.X > r.X+r.W && item.Bounds.Y < more.Y+more.H {
			return
		}
	}
	t.Fatal("a stationary press did not open Pin C")
}

func TestSidebarPinnedSessionOrderMenu(t *testing.T) {
	tt, _ := pinnedSessionTester(t)
	for range 32 {
		if tt.Focused("Pin B") {
			break
		}
		tt.Key(0, ui.KeyTab)
	}
	if !tt.Focused("Pin B") {
		t.Fatal("Tab did not focus Pin B")
	}
	tt.Key(ui.Shift, ui.KeyF10)
	if err := tt.ChooseMenuItem(locales.MoveSessionUp()); err != nil {
		t.Fatal(err)
	}
	frame(tt)
	assertSessionRowOrder(t, tt, "Pin B", "Pin A", "Pin C", "Regular", "Other pin")

	if err := tt.RightClick("Pin B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(locales.MoveSessionUp()); err == nil {
		t.Fatal("Move up should be disabled for the first pin")
	}
	if err := tt.ChooseMenuItem(locales.MoveSessionDown()); err != nil {
		t.Fatal(err)
	}
	frame(tt)
	assertSessionRowOrder(t, tt, "Pin A", "Pin B", "Pin C", "Regular", "Other pin")

	if err := tt.RightClick("Regular"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	if slices.Contains(menu, locales.MoveSessionUp()) || slices.Contains(menu, locales.MoveSessionDown()) {
		t.Fatalf("unpinned session menu includes move commands: %v", menu)
	}
}

func pinnedSessionTester(t *testing.T) (*ui.Tester, string) {
	t.Helper()
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(nil)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	addSession := func(workspaceID, title string, pinned bool) {
		t.Helper()
		x, err := wb.NewSession(workspaceID, fake.Kind, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := wb.Rename(x.ID, title); err != nil {
			t.Fatal(err)
		}
		if pinned {
			if err := wb.SetPinned(x.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	other, err := wb.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addSession(other.ID, "Other pin", true)
	ws, err := wb.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Pin A", "Pin B", "Pin C"} {
		addSession(ws.ID, title, true)
	}
	addSession(ws.ID, "Regular", false)

	sh := shell.New(wb, shell.Options{})
	t.Cleanup(sh.Close)
	tt := ui.NewTester(sh.View, 1100, 900)
	frame(tt)
	return tt, locales.FoldWorkspace(filepath.Base(other.Path))
}

func findSessionRow(t *testing.T, tt *ui.Tester, title string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(title)
	if !ok || r.X >= 260 {
		t.Fatalf("missing sidebar row %q: %v", title, tt.Texts())
	}
	return r
}

func assertSessionRowOrder(t *testing.T, tt *ui.Tester, order ...string) {
	t.Helper()
	var y float32
	for _, title := range order {
		row := findSessionRow(t, tt, title)
		if row.Y <= y {
			t.Fatalf("sidebar row %q at y=%v should follow y=%v in %v", title, row.Y, y, order)
		}
		y = row.Y
	}
}
