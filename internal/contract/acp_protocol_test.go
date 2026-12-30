package contract

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/acp"
	registry "github.com/chldu2000/aibo/internal/agents"
)

// protocolProbe checks how the installed Agent takes each protocol policy,
// sending no prompt: asked in v2 alone it is refused with what it speaks, and
// with auto the session starts all the same, in v1, with its lists. An Agent
// that has learned v2 since is reported, and skipped: there is no fallback to
// see then.
func protocolProbe(t *testing.T, a *acp.Agent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	a.SetPolicy(acp.PolicyV2)
	s, err := a.Start(ctx, agent.StartOptions{Workspace: t.TempDir()})
	if err == nil {
		s.Close()
		t.Skip("the Agent speaks ACP v2 now: check it as docs/acp-agents.md says")
	}
	var v *agent.VersionError
	if !errors.As(err, &v) || !v.Speaks(1) {
		t.Fatalf("in v2 alone: %v", err)
	}
	t.Logf("in v2 alone: %v", err)

	for _, policy := range []acp.Policy{acp.PolicyV1, acp.PolicyAuto} {
		a.SetPolicy(policy)
		began := time.Now()
		s, err := a.Start(ctx, agent.StartOptions{Workspace: t.TempDir()})
		if err != nil {
			t.Fatalf("%s: %v", policy, err)
		}
		t.Logf("%s: started in %v", policy, time.Since(began).Round(time.Millisecond))
		if n, ok := a.Negotiated(); !ok || n.Version != 1 {
			t.Errorf("%s: negotiated %+v", policy, n)
		}
		select {
		case ev := <-s.Events():
			if e, ok := ev.(agent.NativeSessionStarted); !ok || e.ID == "" {
				t.Errorf("%s: first event %+v", policy, ev)
			}
		case <-ctx.Done():
			t.Errorf("%s: no session", policy)
		}
		if in := s.(agent.InputDeclarer).InputSupport(); in[agent.InputText].WhileRunning {
			t.Errorf("%s: a v1 connection offers to append", policy)
		}
		s.Close()
	}

	// The probe for the lists negotiates for itself.
	models, err := a.Models(ctx)
	if err != nil {
		t.Fatalf("auto: models: %v", err)
	}
	modes, err := a.Modes(ctx)
	if err != nil {
		t.Fatalf("auto: modes: %v", err)
	}
	if len(models) == 0 || len(modes) == 0 {
		t.Errorf("auto: %d models, %d modes", len(models), len(modes))
	}
	t.Logf("auto: %d models, %d modes", len(models), len(modes))
}

func TestContractACPFallbackOpenCode(t *testing.T) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run OpenCode")
	}
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("OPENCODE_DISABLE_AUTOUPDATE", "1")
	r := registry.New(registry.Options{})
	if p := os.Getenv("AIBO_OPENCODE"); p != "" {
		r.SetPath(t.Context(), registry.OpenCode, p)
	} else {
		r.Detect(t.Context())
	}
	st := r.Status(registry.OpenCode)
	if !st.Usable() {
		t.Fatalf("OpenCode unavailable: %+v", st)
	}
	t.Logf("OpenCode %s", st.Version)
	for _, x := range r.Agents() {
		if a, ok := x.(*acp.Agent); ok && a.Kind() == registry.OpenCode {
			protocolProbe(t, a)
			return
		}
	}
	t.Fatal("no OpenCode adapter")
}

func TestContractACPFallbackCursor(t *testing.T) {
	_, _, a := cursor(t)
	protocolProbe(t, a)
}
