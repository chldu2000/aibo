package contract

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// Going back with the real Claude Code and Codex, off unless AIBO_CONTRACT=1:
// they use the signed-in accounts, for some 15 tiny turns in all. The only
// files changed, and restored, are ones the test made in a temporary folder.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run 'ContractRollBack|ContractRevert|ContractRewindFiles' -v -timeout 30m
//
// AIBO_CONTRACT_CAPTURE records what is said, as for branch_test.go.

// userMessages are the numbers of the messages the user sent.
func (e *env) userMessages(id string) []int {
	e.t.Helper()
	ms, err := e.Messages(id)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []int
	for _, m := range ms {
		if m.Kind == model.UserMessage {
			out = append(out, m.Seq)
		}
	}
	return out
}

func (e *env) preview(id string, seq int) workbench.RollbackPreview {
	e.t.Helper()
	p, err := e.PreviewRollback(id, seq)
	if err != nil {
		e.t.Fatal(err)
	}
	if p.Blocked != nil || p.FilesErr != nil {
		e.t.Fatalf("blocked: %v, files: %v", p.Blocked, p.FilesErr)
	}
	return p
}

func (e *env) goBack(id string, p workbench.RollbackPreview, c workbench.RollbackChoice) {
	e.t.Helper()
	r, err := e.RollBack(id, p, c)
	if err != nil || !r.Whole() {
		e.t.Fatalf("result = %+v, %v", r, err)
	}
}

// Gone back over, the second turn is out of the context and the first is
// still in it, also when aibo starts again before the next message; its
// messages stay on record.
func TestContractRollBack(t *testing.T) {
	branchers(t, func(t *testing.T, e *env, s model.Session, _ string) {
		e.ask(s.ID, "The first code word is PELICAN. Reply with OK.")
		e.ask(s.ID, "The second code word is WALRUS. Reply with OK.")
		before, _ := e.Session(s.ID)
		p := e.preview(s.ID, e.userMessages(s.ID)[1])
		if p.Context != nil || len(p.Turns) != 1 {
			t.Fatalf("preview = %+v", p)
		}
		e.goBack(s.ID, p, workbench.RollbackChoice{Context: true})

		e = e.restart()
		knows(t, "the session", e.ask(s.ID, "Another code word is OTTER. "+recall), []string{"PELICAN"}, []string{"WALRUS"})
		after, _ := e.Session(s.ID)
		t.Logf("went back in the same native session: %v", after.NativeID() == before.NativeID())
		ms, err := e.Messages(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		var kept strings.Builder
		for _, m := range ms {
			kept.WriteString(m.Text)
		}
		if !strings.Contains(kept.String(), "WALRUS") {
			t.Error("the messages gone back over are gone")
		}

		e.goBack(s.ID, e.preview(s.ID, e.userMessages(s.ID)[0]), workbench.RollbackChoice{Context: true})
		knows(t, "the session, emptied,", e.ask(s.ID, recall), nil, []string{"PELICAN", "WALRUS", "OTTER"})
	})
}

// thread/revert itself, which TestContractRollBack cannot tell from the fork
// that stands in for it. Refused, it is skipped with Codex's reason; neither
// done nor refused, it fails.
func TestContractRevert(t *testing.T) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real Codex")
	}
	path, err := exec.LookPath(string(codex.Kind))
	if err != nil {
		t.Skip("no codex on PATH")
	}
	a := codex.New(path)
	a.Configure(recorded(t, path))
	native, err := a.Start(t.Context(), agent.StartOptions{Workspace: t.TempDir(), Mode: "read-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	// ask returns the Agent's words and where the turn ended.
	ask := func(text string) (string, string) {
		t.Helper()
		if err := native.Send(t.Context(), agent.Turn{ID: "t", Text: text}); err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		guard := time.After(4 * time.Minute)
		for {
			select {
			case ev, ok := <-native.Events():
				if !ok {
					t.Fatal("Codex exited")
				}
				switch ev := ev.(type) {
				case agent.ReplyDelta:
					said.WriteString(ev.Text)
				case agent.ReplyDone:
					said.WriteString(ev.Text)
				case agent.ApprovalRequested:
					t.Fatalf("it asks for %s", ev.Action)
				case agent.TurnEnded:
					if ev.Reason != agent.EndCompleted {
						t.Fatalf("the turn ended %q", ev.Reason)
					}
					return said.String(), ev.Boundary
				}
			case <-guard:
				t.Fatal("timed out")
			}
		}
	}
	_, first := ask("The first code word is PELICAN. Reply with OK.")
	_, second := ask("The second code word is WALRUS. Reply with OK.")
	err = native.(agent.Reverter).Revert(t.Context(), agent.RevertPoint{Before: second, Keep: first})
	if agent.IsUndelivered(err) {
		t.Skipf("Codex refuses thread/revert here, and aibo forks instead: %v", err)
	}
	if err != nil {
		t.Fatalf("neither done nor refused: %v", err)
	}
	said, _ := ask(recall)
	knows(t, "the thread", said, []string{"PELICAN"}, []string{"WALRUS"})
}

// Claude Code puts back what its own tools changed since a message, and only
// when told to; a preview the user has changed files since is refused.
func TestContractRewindFiles(t *testing.T) {
	branchers(t, func(t *testing.T, e *env, s model.Session, dir string) {
		if s.Agent != claude.Kind {
			t.Skip("it keeps no checkpoints")
		}
		notes, added := filepath.Join(dir, "notes.txt"), filepath.Join(dir, "added.txt")
		write := func(text string) {
			t.Helper()
			if err := os.WriteFile(notes, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		holds := func(when, word string, withAdded bool) {
			t.Helper()
			if b, _ := os.ReadFile(notes); !strings.Contains(string(b), word) || exists(added) != withAdded {
				t.Fatalf("%s: notes.txt holds %q, added.txt there: %v", when, b, exists(added))
			}
		}
		write("ALPHA\n")
		// Edits in the temporary folder need no answer; all else is refused.
		if err := e.SetMode(s.ID, "acceptEdits"); err != nil {
			t.Fatal(err)
		}
		e.ask(s.ID, "The first code word is PELICAN. Reply with OK.")
		e.ask(s.ID, "The second code word is WALRUS. With your Read and Edit tools, replace ALPHA with OTTER in "+notes+
			". Then with your Write tool, create "+added+" containing HERON. Do not use the shell. Reply with OK.")
		holds("changed", "OTTER", true)

		// Resumed, the native session still has the checkpoint.
		e = e.restart()
		seq := e.userMessages(s.ID)[1]
		seen := e.preview(s.ID, seq)
		if seen.Files == nil {
			t.Fatal("no checkpoint")
		}
		t.Logf("files: %+v", *seen.Files)
		if len(seen.Files.Files) != 2 {
			t.Errorf("%d files", len(seen.Files.Files))
		}
		for _, f := range seen.Files.Files {
			if f.Later {
				t.Errorf("%s is said to have changed later", f.Path)
			}
		}
		holds("previewed", "OTTER", true)

		// Longer after the turn than file times are compared by.
		time.Sleep(2 * time.Second)
		write("OTTER, and the user's words\n")
		files := workbench.RollbackChoice{Files: true}
		if _, err := e.RollBack(s.ID, seen, files); !errors.Is(err, workbench.ErrPreviewStale) {
			t.Fatalf("on a stale preview: %v", err)
		}
		holds("refused", "the user's words", true)

		p := e.preview(s.ID, seq)
		later := 0
		for _, f := range p.Files.Files {
			if f.Later {
				later++
			}
		}
		if later != 1 {
			t.Errorf("%d files are said to have changed later: %+v", later, p.Files.Files)
		}
		e.goBack(s.ID, p, files)
		holds("restored", "ALPHA", false)
		knows(t, "the session, its context left,", e.ask(s.ID, recall), []string{"PELICAN", "WALRUS"}, nil)

		// The context goes back by a fork, which has no checkpoints of before.
		e.goBack(s.ID, e.preview(s.ID, seq), workbench.RollbackChoice{Context: true})
		knows(t, "the session, gone back,", e.ask(s.ID, recall), []string{"PELICAN"}, []string{"WALRUS"})
		if p := e.preview(s.ID, e.userMessages(s.ID)[0]); p.Files != nil {
			t.Errorf("files are offered from another native session: %+v", p.Files)
		}
	})
}
