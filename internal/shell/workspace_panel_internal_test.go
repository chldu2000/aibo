package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// A preview and a diff read again stay scrolled where they were, and take
// content that became shorter than that.
func TestRefreshKeepsScroll(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	write := func(name, last string, lines int) {
		t.Helper()
		var b strings.Builder
		for i := range lines {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(b.String()+last+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("tracked.txt", "base", 0)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "base"}} {
		args = append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(nil)}})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	ws, _ := wb.AddWorkspace(root)
	x, _ := wb.NewSession(ws.ID, fake.Kind, "")
	s := New(wb, Options{Only: x.ID})
	defer s.Close()
	tt := ui.NewTester(s.View, 1300, 800)
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
			tt.Frame()
			tt.Advance(time.Second)
			if cond() {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: %q", what, tt.Texts())
			}
		}
	}
	p := s.workspacePanel(ws.ID)
	s.detail.open = true
	for _, c := range []struct {
		name, file, page string
		change           *workbench.GitChange
	}{
		{"preview", "tracked.txt", "files", nil},
		{"diff", "tracked.txt", "git", &workbench.GitChange{Group: workbench.GitUnstaged, Code: "M", Path: "tracked.txt"}},
		{"added", "added.txt", "git", &workbench.GitChange{Group: workbench.GitUntracked, Code: "?", Path: "added.txt"}},
	} {
		write(c.file, "first", 300)
		s.showPage(c.page)
		wb.RefreshWorkspace(ws.ID)
		if c.change == nil {
			p.file = c.file
		} else {
			p.change = c.change
		}
		has := func(last string) func() bool {
			return func() bool {
				if c.change == nil {
					return strings.Contains(p.previewText, last)
				}
				return p.diffFor == *c.change && strings.Contains(p.diffValue.Patch+p.diffValue.AddedText, last)
			}
		}
		scrolled := func() float64 {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			if c.change == nil {
				return p.editor.ScrollY()
			}
			return p.diffView.ScrollY()
		}
		until(c.name, has("first"))
		tt.Scroll(1100, 450, 0, 900)
		if y := scrolled(); y != 900 {
			t.Fatalf("%s: scrolled to %v", c.name, y)
		}
		write(c.file, "second", 300)
		wb.RefreshWorkspace(ws.ID)
		until(c.name, has("second"))
		if y := scrolled(); y != 900 {
			t.Errorf("%s: read again, scrolled to %v", c.name, y)
		}
		write(c.file, "third", 1)
		wb.RefreshWorkspace(ws.ID)
		until(c.name, has("third"))
		// The preview may scroll until its last line is on top.
		if y := scrolled(); y > 60 {
			t.Errorf("%s: shorter, scrolled to %v", c.name, y)
		}
	}
}
