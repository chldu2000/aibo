package agents_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agents"
)

// Without the setting an Agent is spoken to in v1, and its file stays as it
// was; a choice made, v1 too, is kept.
func TestProtocolSetting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	seed := `[{"id":"old","name":"Old","command":"old"},{"id":"new","name":"New","command":"new","protocol":"auto"}]`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	open := func() *agents.Registry {
		t.Helper()
		r, err := agents.Open(dir, agents.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	if p, ok := r.Protocol("old"); !ok || p != (agents.Protocol{Policy: agents.PolicyV1}) {
		t.Errorf("without the setting: %+v", p)
	}
	if p, _ := r.Protocol("new"); p.Policy != agents.PolicyAuto {
		t.Errorf("set: %+v", p)
	}
	if p, ok := r.Protocol(agents.OpenCode); !ok || p.Policy != agents.PolicyV1 {
		t.Errorf("built in: %+v", p)
	}
	if _, ok := r.Protocol("claude"); ok {
		t.Error("an Agent of another protocol has one")
	}

	c, _ := r.ACPConfig("old")
	c.Name = "Renamed"
	if _, err := r.EditACP(c); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Count(string(b), "protocol") != 1 {
		t.Errorf("the default was written: %s", b)
	}
	before := r.Agents()
	c.Protocol = agents.PolicyV1
	a, err := r.EditACP(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range before {
		if x == a {
			t.Error("the adapter, and what its probe learned, was kept")
		}
	}
	if got, _ := open().ACPConfig("old"); got.Protocol != agents.PolicyV1 {
		t.Errorf("chosen v1 was read back as %q", got.Protocol)
	}
	c.Protocol = "v3"
	if _, err := r.EditACP(c); !errors.Is(err, agents.ErrInvalidProtocol) {
		t.Errorf("v3: %v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(seed, "auto", "2", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.Open(dir, agents.Options{}); !errors.Is(err, agents.ErrInvalidProtocol) {
		t.Errorf("a file with another word: %v", err)
	}
}
