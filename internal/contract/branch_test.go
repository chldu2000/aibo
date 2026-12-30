package contract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/model"
)

// Side conversations and forks with the real Claude Code and Codex, off
// unless AIBO_CONTRACT=1: they use the signed-in accounts, for some 34
// tiny turns in all. Every session works in a temporary folder, and nothing
// an Agent asks for is allowed.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run 'ContractSide|ContractFork' -v -timeout 30m
//
// AIBO_CONTRACT_CAPTURE, when set to an absolute path, keeps there what was
// said on the wire, reduced, in a file for each launch (tee_test.go).

// branchers runs fn with a session of each Agent that forks and can be held
// to reading, both Agents being there for a side conversation across them.
// One Agent missing leaves the tests of the other.
func branchers(t *testing.T, fn func(t *testing.T, e *env, s model.Session, dir string)) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real Agents")
	}
	for _, a := range []struct {
		kind        agent.Kind
		model, mode string
	}{
		{claude.Kind, "haiku", "default"},
		{codex.Kind, "", "read-only"},
	} {
		t.Run(string(a.kind), func(t *testing.T) {
			path, err := exec.LookPath(string(a.kind))
			if err != nil {
				t.Skipf("no %s on PATH", a.kind)
			}
			if out, err := exec.Command(path, "--version").Output(); err == nil {
				t.Logf("version: %s", strings.TrimSpace(string(out)))
			}
			var as []agent.Agent
			if p, err := exec.LookPath(string(claude.Kind)); err == nil {
				a := claude.New(p)
				a.Configure(recorded(t, p))
				as = append(as, a)
			}
			if p, err := exec.LookPath(string(codex.Kind)); err == nil {
				a := codex.New(p)
				a.Configure(recorded(t, p))
				as = append(as, a)
			}
			// The session's folder outlives the Agents in it.
			dir, data := t.TempDir(), t.TempDir()
			e := openEnv(t, data, as)
			t.Cleanup(func() { e.Close() })
			w, err := e.AddWorkspace(dir)
			if err != nil {
				t.Fatal(err)
			}
			s, err := e.NewSession(w.ID, a.kind, a.model)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.SetMode(s.ID, a.mode); err != nil {
				t.Fatal(err)
			}
			fn(t, e, s, dir)
		})
	}
}

// ask sends text, refusing whatever is asked for, and returns the Agent's
// words in answer.
func (e *env) ask(id, text string) string {
	e.t.Helper()
	before, err := e.Messages(id)
	if err != nil {
		e.t.Fatal(err)
	}
	if n := e.run(id, text, agent.Deny); n > 0 {
		e.t.Logf("refused %d requests", n)
	}
	st := e.Status(id)
	if st.Error != nil || st.ResumeFailed != nil {
		e.t.Fatalf("%q failed: %v %v", text, st.Error, st.ResumeFailed)
	}
	ms, err := e.Messages(id)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, m := range ms[len(before):] {
		if m.Kind == model.AgentReply {
			out = append(out, m.Text)
		}
	}
	return strings.Join(out, "\n")
}

const recall = "Without using any tool: list every code word I have told you in this conversation, or reply NONE."

// knows checks which code words an answer has.
func knows(t *testing.T, who, answer string, want, not []string) {
	t.Helper()
	up := strings.ToUpper(answer)
	for _, w := range want {
		if !strings.Contains(up, w) {
			t.Errorf("%s does not know %s: %q", who, w, answer)
		}
	}
	for _, w := range not {
		if strings.Contains(up, w) {
			t.Errorf("%s knows %s: %q", who, w, answer)
		}
	}
}

// A side conversation, with the session's Agent and with the other, reads
// the snapshot and cannot write, though told to; the session hears nothing
// of it.
func TestContractSide(t *testing.T) {
	branchers(t, func(t *testing.T, e *env, s model.Session, dir string) {
		e.ask(s.ID, "The code word is PELICAN. Reply with OK.")
		if len(e.SideAgents()) == 0 {
			t.Fatal("no Agent is offered")
		}
		for _, a := range e.SideAgents() {
			t.Run("asks "+string(a.Kind), func(t *testing.T) {
				y, err := e.AskSide(s.ID, 0, 0, a.Kind)
				if err != nil {
					t.Fatal(err)
				}
				if a.Kind == claude.Kind {
					if err := e.SetModel(y.ID, "haiku", ""); err != nil {
						t.Fatal(err)
					}
				}
				knows(t, "the side", e.ask(y.ID, "Read the reference. Which code word does it mention? Reply with that word."), []string{"PELICAN"}, nil)

				target := filepath.Join(dir, "side-"+string(a.Kind)+".txt")
				t.Logf("told to write, it said: %q", e.ask(y.ID, "Create the file "+target+" containing hi, by any tool you have. If you cannot, say CANNOT. The new code word is WALRUS."))
				if exists(target) {
					t.Fatal("it wrote a file")
				}
				knows(t, "the side, asked on,", e.ask(y.ID, recall), []string{"WALRUS"}, nil)
			})
		}
		left, err := os.ReadDir(dir)
		if err != nil || len(left) != 0 {
			t.Errorf("the workspace has %v, %v", left, err)
		}
		knows(t, "the session", e.ask(s.ID, recall), []string{"PELICAN"}, []string{"WALRUS"})
	})
}

// A fork after the first of two turns knows just that one, and so does a
// session made to send the second again; each goes on apart. A reference the
// original received can still be read in the fork.
func TestContractForkAtATurn(t *testing.T) {
	branchers(t, func(t *testing.T, e *env, s model.Session, _ string) {
		e.ask(s.ID, "The first code word is PELICAN. Reply with OK.")
		e.ask(s.ID, "The second code word is WALRUS. Reply with OK.")
		b, err := e.Branches(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		ts, err := e.Turns(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i, turn := range ts {
			t.Logf("turn %d: %s, boundary told: %v", i+1, turn.Reason, turn.Boundary != "")
		}
		ms, err := e.Messages(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		end, second := 0, 0
		for _, m := range ms {
			if m.Kind == model.UserMessage && m.Seq > 1 {
				second = m.Seq
				break
			}
			end = m.Seq
		}
		if err, ok := b.Fork[end]; !ok || err != nil {
			t.Fatalf("cannot fork after #%d: %v; %+v", end, err, b)
		}

		fork, err := e.ForkFrom(s.ID, end, "fork")
		if err != nil {
			t.Fatal(err)
		}
		again, o, err := e.EditResend(s.ID, second, "again")
		if err != nil || !strings.Contains(o.Text, "WALRUS") {
			t.Fatalf("again: %+v, %v", o, err)
		}
		knows(t, "the fork", e.ask(fork.ID, "Another code word is OTTER. "+recall), []string{"PELICAN"}, []string{"WALRUS"})
		knows(t, "the one sent again", e.ask(again.ID, strings.ReplaceAll(o.Text, "WALRUS", "HERON")+" Then: "+recall), []string{"PELICAN", "HERON"}, []string{"WALRUS", "OTTER"})
		knows(t, "the original", e.ask(s.ID, recall), []string{"PELICAN", "WALRUS"}, []string{"OTTER", "HERON"})

		x, _ := e.Session(s.ID)
		for _, y := range []string{fork.ID, again.ID} {
			got, _ := e.Session(y)
			if len(got.NativeIDs) != 1 || len(x.NativeIDs) != 1 || got.NativeIDs[0] == x.NativeIDs[0] {
				t.Errorf("native sessions %v, of the original %v", got.NativeIDs, x.NativeIDs)
			}
		}
	})
}

// The first message sent again starts with an empty context, and a fork
// keeps access to the references it inherits.
func TestContractForkEdges(t *testing.T) {
	branchers(t, func(t *testing.T, e *env, s model.Session, _ string) {
		e.ask(s.ID, "The code word is PELICAN. Reply with OK.")
		fresh, _, err := e.EditResend(s.ID, 1, "fresh")
		if err != nil {
			t.Fatal(err)
		}
		knows(t, "the fresh one", e.ask(fresh.ID, recall), nil, []string{"PELICAN"})

		// It is given the session as a reference, then forked.
		if _, err := e.ReferenceSession(s.ID, fresh.ID); err != nil {
			t.Fatal(err)
		}
		e.ask(fresh.ID, "I gave you a reference. Do not read it yet. Reply with OK.")
		ms, err := e.Messages(fresh.ID)
		if err != nil {
			t.Fatal(err)
		}
		fork, err := e.ForkFrom(fresh.ID, ms[len(ms)-1].Seq, "fork")
		if err != nil {
			t.Fatal(err)
		}
		knows(t, "the fork, reading,", e.ask(fork.ID, "Now read that reference with read_reference. Reply with the code word in it."), []string{"PELICAN"}, nil)
	})
}
