package agents_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/internal/agents/testdata/fakecli"
)

// historySupport checks the Agent and asks its adapter what it offers.
func historySupport(t *testing.T, r *agents.Registry, kind agent.Kind) agent.HistorySupport {
	t.Helper()
	r.Check(t.Context(), kind)
	if st := r.Status(kind); st.State != agents.Ready {
		t.Fatalf("%s is not ready: %+v", kind, st)
	}
	for _, a := range r.Agents() {
		if a.Kind() == kind {
			s, err := a.(agent.HistoryProvider).HistorySupport(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	t.Fatalf("no adapter of %s", kind)
	return agent.HistorySupport{}
}

// Histories are read from the built-in OpenCode run as aibo runs it, and not
// from whatever else says it is the same version.
func TestHistoryOfBuiltinOnly(t *testing.T) {
	const verified = "2.4.2"
	readable := agent.HistorySupport{List: true, Read: true, Resume: true}
	unsafe := agent.HistorySupport{List: true, Resume: true, ReadUnsafe: true}
	bin, other := t.TempDir(), t.TempDir()
	path := fakecli.Install(t, bin, "opencode", verified, true)
	wrapper := fakecli.Install(t, other, "wrapper", verified, true)
	open := func(dir string) *agents.Registry {
		t.Helper()
		r, err := agents.Open(dir, agents.Options{Shell: shellWith(t), Dirs: []string{bin}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	check := func(what string, got, want agent.HistorySupport) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}

	r := open(t.TempDir())
	check("built in", historySupport(t, r, agents.OpenCode), readable)
	r.SetPath(t.Context(), agents.OpenCode, path)
	check("its executable chosen", historySupport(t, r, agents.OpenCode), readable)
	r.SetPath(t.Context(), agents.OpenCode, wrapper)
	check("another executable chosen", historySupport(t, r, agents.OpenCode), unsafe)
	r.SetPath(t.Context(), agents.OpenCode, "")
	check("found again", historySupport(t, r, agents.OpenCode), readable)

	// Registered by the user, even with the very same executable.
	for id, command := range map[agent.Kind]string{"same": path, "named": "opencode", "wrapped": wrapper} {
		if _, err := r.AddACP(agents.ACPConfig{ID: id, Name: "OpenCode", Command: command, Args: []string{"acp"}}); err != nil {
			t.Fatal(err)
		}
		check("registered as "+string(id), historySupport(t, r, id), unsafe)
	}

	// The built-in registration, edited to run something else.
	for what, edit := range map[string]func(*agents.ACPConfig){
		"another command": func(c *agents.ACPConfig) { c.Command = wrapper },
		"other arguments": func(c *agents.ACPConfig) { c.Args = []string{"acp", "--pure"} },
	} {
		r := open(t.TempDir())
		c, _ := r.ACPConfig(agents.OpenCode)
		edit(&c)
		if _, err := r.EditACP(c); err != nil {
			t.Fatal(err)
		}
		check(what, historySupport(t, r, agents.OpenCode), unsafe)
	}

	// A version not verified.
	newer := t.TempDir()
	r = open(t.TempDir())
	r.SetPath(t.Context(), agents.OpenCode, fakecli.Install(t, newer, "opencode", "2.4.3", true))
	check("another version", historySupport(t, r, agents.OpenCode), unsafe)
}

func TestHistoryOfCursorInstall(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the launcher is Windows only")
	}
	root, node := fakeCursor(t, "2026.11.22")
	r, err := agents.Open(t.TempDir(), agents.Options{Shell: shellWith(t), Dirs: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	if s := historySupport(t, r, agents.Cursor); !s.Read {
		t.Errorf("built in: %+v", s)
	}
	r.SetPath(t.Context(), agents.Cursor, node)
	if s := historySupport(t, r, agents.Cursor); !s.Read {
		t.Errorf("its node.exe chosen: %+v", s)
	}
	launcher := filepath.Join(root, "cursor-agent.cmd")
	if _, err := r.AddACP(agents.ACPConfig{ID: "mine", Name: "Cursor", Command: launcher, Args: []string{"acp"}}); err != nil {
		t.Fatal(err)
	}
	if s := historySupport(t, r, "mine"); s.Read || !s.ReadUnsafe {
		t.Errorf("registered by the user: %+v", s)
	}
}
