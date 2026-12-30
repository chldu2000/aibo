package contract

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// Steering with the real Claude Code and Codex, off unless AIBO_CONTRACT=1:
// it uses the signed-in accounts, for some twenty tiny turns. Each session
// works in a temporary folder of its own, in the mode that asks (Claude Code)
// or cannot write (Codex). Of what the Agents ask for, only the command that
// waits a few seconds is allowed.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run ContractSteer -v -timeout 30m
//
// AIBO_CONTRACT_CAPTURE, when set to an absolute path, keeps there what was
// said on the wire, reduced (tee_test.go), for testdata.

// waits is a pattern for just the command, also in the shell an Agent wraps
// it in.
func waits(command string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)^("?[^"'|&;]*\b(sh|bash|zsh|pwsh|powershell)(\.exe)?"?( -NoProfile)? (-lc|-c|-Command) )?["']?` + regexp.QuoteMeta(command) + `["']?$`)
}

// steerers runs fn with each Agent that steers.
func steerers(t *testing.T, fn func(*testing.T, *steerEnv)) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real Agents")
	}
	for _, a := range []struct {
		kind                 agent.Kind
		model, mode, command string
		start                func(path string, env []string) agent.Agent
	}{
		// Claude Code may turn down a bare sleep: it is in a script.
		{claude.Kind, "haiku", "default", "sh pause.sh", func(path string, env []string) agent.Agent {
			a := claude.New(path)
			a.Configure(path, env)
			return a
		}},
		// The same in sh and in PowerShell.
		{codex.Kind, "", "read-only", "sleep 8", func(path string, env []string) agent.Agent {
			a := codex.New(path)
			a.Configure(path, env)
			return a
		}},
	} {
		t.Run(string(a.kind), func(t *testing.T) {
			path, err := exec.LookPath(string(a.kind))
			if err != nil {
				t.Skipf("no %s on PATH", a.kind)
			}
			if out, err := exec.Command(path, "--version").Output(); err == nil {
				t.Logf("version: %s", strings.TrimSpace(string(out)))
			}
			e := openEnv(t, t.TempDir(), []agent.Agent{a.start(recorded(t, path))})
			t.Cleanup(func() { e.Close() })
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "pause.sh"), []byte("sleep 8\n"), 0o644); err != nil {
				t.Fatal(err)
			}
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
			fn(t, &steerEnv{env: e, id: s.ID, command: a.command})
		})
	}
}

// steerEnv is a session of an Agent that steers.
type steerEnv struct {
	*env
	id string
	// command is the one that waits.
	command string
}

// wait waits for cond, or for the session to be done, answering what the
// Agent asks meanwhile: only the command is allowed. It reports whether cond
// held.
func (e *steerEnv) wait(what string, cond func() bool) bool {
	e.t.Helper()
	for {
		met := false
		e.until(func() bool {
			met = cond()
			return met || e.pending(e.id) != nil || !e.Status(e.id).Running
		})
		a := e.pending(e.id)
		if met || a == nil {
			return met
		}
		want := agent.Deny
		if waits(e.command).MatchString(strings.TrimSpace(a.Command)) {
			want = agent.AllowOnce
		} else {
			e.t.Logf("waiting for %s, refused %q (%s)", what, a.Command, a.Action)
		}
		answered := false
		for _, o := range a.Options {
			if o.Kind == want && !answered {
				answered = e.Approve(e.id, a.ID, o.ID, "") == nil
			}
		}
		if !answered {
			e.t.Fatalf("cannot answer %+v", a)
		}
	}
}

// done waits for the session to be done, whatever is left in its queue.
func (e *steerEnv) done() {
	e.t.Helper()
	e.wait("the end", func() bool { return false })
	if st := e.Status(e.id); st.Error != nil {
		e.t.Fatalf("the Agent reported: %v", st.Error)
	}
}

func (e *steerEnv) messages() []model.Message {
	ms, err := e.Messages(e.id)
	if err != nil {
		e.t.Fatal(err)
	}
	return ms
}

// waiting has the Agent run the command, then do what text says, and returns
// while the command runs.
func (e *steerEnv) waiting(text string) {
	e.t.Helper()
	if err := e.Send(e.id, "Run exactly this command with your shell tool, once, in the foreground: `"+e.command+"`. "+text); err != nil {
		e.t.Fatal(err)
	}
	if !e.wait("the command", func() bool {
		for _, m := range e.messages() {
			if m.Tool != nil && !m.Tool.Done && strings.Contains(string(m.Tool.Input), e.command) {
				return e.CanSteer(e.id, workbench.Outgoing{Text: "x"}) == nil
			}
		}
		return false
	}) {
		e.t.Fatalf("it never ran the command: %+v", e.messages())
	}
}

// find returns the user message that says word, or nil.
func (e *steerEnv) find(word string) *model.Message {
	var found *model.Message
	for _, m := range e.messages() {
		if m.Kind == model.UserMessage && strings.Contains(m.Text, word) {
			if found != nil {
				e.t.Errorf("%q is recorded twice", m.Text)
			}
			found = &m
		}
	}
	return found
}

// repliedIn reports whether the Agent said word in turn, after seq.
func (e *steerEnv) repliedIn(turn, word string, seq int) bool {
	for _, m := range e.messages() {
		if m.Kind == model.AgentReply && m.TurnID == turn && m.Seq > seq && strings.Contains(m.Text, word) {
			return true
		}
	}
	return false
}

func (e *steerEnv) turns() []model.Turn {
	ts, err := e.Turns(e.id)
	if err != nil {
		e.t.Fatal(err)
	}
	return ts
}

// A message steered while a tool runs joins that turn: confirmed, answered in
// it, and beginning none of its own.
func TestContractSteerWhileAToolRuns(t *testing.T) {
	steerers(t, func(t *testing.T, e *steerEnv) {
		e.waiting("Then reply with one word: ALPHA, or, if I tell you another word meanwhile, that word instead.")
		if err := e.SteerMessage(e.id, workbench.Outgoing{Text: "The word is now PELICAN."}); err != nil {
			t.Fatal(err)
		}
		e.done()
		m := e.find("PELICAN")
		if m == nil {
			t.Fatalf("not recorded; the queue: %+v", e.Queue(e.id))
		}
		ts := e.turns()
		if len(ts) != 1 || !m.Steered || m.TurnID != ts[0].ID || m.Delivery != model.Accepted {
			t.Errorf("%d turns; the message = %+v", len(ts), *m)
		}
		if !e.repliedIn(m.TurnID, "PELICAN", m.Seq) {
			t.Errorf("the model did not follow it: %+v", e.messages())
		}
		t.Logf("confirmed by %s", m.DeliveryBy)
	})
}

// A message steered as its turn ends goes one of three ways: it joins, begins
// the next turn, or certainly did not arrive. Which one is chance, and
// logged; that aibo keeps the turns apart is checked.
func TestContractSteerAsTheTurnEnds(t *testing.T) {
	steerers(t, func(t *testing.T, e *steerEnv) {
		for i, word := range []string{"PELICAN", "WALRUS", "OTTER"} {
			before := len(e.turns())
			if err := e.Send(e.id, "Reply with one word: ALPHA"); err != nil {
				t.Fatal(err)
			}
			// Sooner each time.
			e.wait("the reply", func() bool {
				ms := e.messages()
				last := ms[len(ms)-1]
				return last.Kind == model.AgentReply && (i > 0 || last.State.Ended())
			})
			if err := e.SteerMessage(e.id, workbench.Outgoing{Text: "Now reply with one word: " + word}); err != nil {
				t.Logf("%s: refused at once, the turn being over: %v", word, err)
				e.done()
				continue
			}
			e.done()
			ts := e.turns()
			m := e.find(word)
			switch q := e.Queue(e.id).Items; {
			case m != nil && m.Steered && m.TurnID == ts[before].ID && len(ts) == before+1:
				t.Logf("%s: joined the turn", word)
			case m != nil && !m.Steered && len(ts) == before+2 && m.TurnID == ts[before+1].ID:
				t.Logf("%s: began the next turn", word)
			case m == nil && len(q) == 1 && q[0].State == model.QueuedNotSteered:
				t.Logf("%s: did not arrive: %v", word, q[0].Err)
				if err := e.RemoveQueued(e.id, q[0].ID, q[0].Version); err != nil {
					t.Fatal(err)
				}
				continue
			default:
				t.Fatalf("%s: message %+v, turns %+v, queue %+v", word, m, ts[before:], q)
			}
			if !e.repliedIn(m.TurnID, word, m.Seq) {
				t.Errorf("%s: no reply to it in its turn: %+v", word, e.messages())
			}
		}
	})
}

// Stopped with a message on its way, nothing goes on by itself: the message
// is known to have arrived or not, and the session takes the next one.
func TestContractSteerThenStop(t *testing.T) {
	steerers(t, func(t *testing.T, e *steerEnv) {
		e.waiting("Then reply with one word: ALPHA")
		if err := e.SteerMessage(e.id, workbench.Outgoing{Text: "Reply with PELICAN instead."}); err != nil {
			t.Fatal(err)
		}
		// Handed over by now, as far as the Agent lets that be known.
		time.Sleep(time.Second)
		if err := e.Stop(e.id); err != nil {
			t.Fatal(err)
		}
		e.done()
		q := e.Queue(e.id)
		switch m := e.find("PELICAN"); {
		case m != nil:
			t.Logf("it had joined, steered: %v", m.Steered)
		case len(q.Items) == 1 && q.Items[0].State == model.QueuedNotSteered:
			t.Log("taken back")
		default:
			t.Errorf("unsettled: %+v", q)
		}
		// Anything it still did by itself would show by now.
		time.Sleep(5 * time.Second)
		if e.Status(e.id).Running {
			t.Error("it went on after the stop")
		}
		if err := e.ClearQueue(e.id, e.Queue(e.id).Revision); err != nil {
			t.Fatal(err)
		}
		if err := e.Send(e.id, "Reply with one word: WALRUS"); err != nil {
			t.Fatal(err)
		}
		e.done()
		ts := e.turns()
		if last := ts[len(ts)-1]; !last.Succeeded() || !e.repliedIn(last.ID, "WALRUS", 0) {
			t.Errorf("the turn after the stop = %+v: %+v", last, e.messages())
		}
	})
}

// The command allowed is just the one.
func TestWaitingIsAllThatIsAllowed(t *testing.T) {
	for cmd, want := range map[string]bool{
		"sleep 8":                 true,
		"/bin/bash -lc 'sleep 8'": true,
		`"C:\Program Files\PowerShell\7\pwsh.exe" -Command "sleep 8"`: true,
		`powershell.exe -NoProfile -Command 'sleep 8'`:                true,
		"sleep 80":                    false,
		"sleep 8; rm x":               false,
		"rm x && sleep 8":             false,
		"bash -c 'rm x; sleep 8'":     false,
		"rm x | bash -c 'sleep 8'":    false,
		"":                            false,
		"cat x > y; bash -c sleep 8 ": false,
	} {
		if waits("sleep 8").MatchString(cmd) != want {
			t.Errorf("%q: allowed %v", cmd, !want)
		}
	}
}
