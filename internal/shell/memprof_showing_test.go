package shell_test

import (
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
)

// TestOpenShowsLoadedSession checks what the memory scenarios wait on
// (cmd/aibo's shellDriver): once the window opens a session and draws,
// the workbench says it shows it with its messages loaded, and stops
// saying so when another session replaces it.
func TestOpenShowsLoadedSession(t *testing.T) {
	dir := t.TempDir()
	w, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(fake.Demo)}})
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := w.AddWorkspace(t.TempDir())
	a, _ := w.NewSession(ws.ID, fake.Kind, "")
	b, _ := w.NewSession(ws.ID, fake.Kind, "")
	w.Close()
	// Opened again, no session's messages are loaded.
	w, err = workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(fake.Demo)}})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.Showing(a.ID) || w.MemoryStats().LoadedSessions != 0 {
		t.Fatalf("showing before any window: %+v", w.MemoryStats())
	}
	sh := shell.New(w, shell.Options{})
	defer sh.Close()
	tt := ui.NewTester(sh.View, 850, 650)
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			tt.Frame()
			if cond() {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	for range 3 {
		sh.Open(a.ID)
		until("a to show", func() bool { return w.Showing(a.ID) && !w.Showing(b.ID) })
		sh.Open(b.ID)
		until("b to show", func() bool { return w.Showing(b.ID) && !w.Showing(a.ID) })
	}
	if s := w.MemoryStats(); s.LoadedSessions != 2 {
		t.Fatalf("stats %+v", s)
	}
}
