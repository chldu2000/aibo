package codex_test

// Contract tests with the real codex on this machine: off unless
// AIBO_CONTRACT=1, as they use the signed-in account. Their threads stay
// in Codex's own history (~/.codex), as aibo's threads do. Rerun them
// whenever Codex updates.
//
//	AIBO_CONTRACT=1 CGO_ENABLED=0 go test ./internal/agent/codex -run Contract -v

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func contract(t *testing.T) string {
	t.Helper()
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real codex")
	}
	path, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("no codex on PATH")
	}
	return path
}

type env struct {
	*workbench.Workbench
	changes chan struct{}
}

func openEnv(t *testing.T, dir, path string) *env {
	t.Helper()
	w, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{codex.New(path)}})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{Workbench: w, changes: make(chan struct{}, 4096)}
	w.Subscribe(func(workbench.Change) {
		select {
		case e.changes <- struct{}{}:
		default:
		}
	})
	return e
}

func (e *env) until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := time.After(4 * time.Minute)
	for !cond() {
		select {
		case <-e.changes:
		case <-guard:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (e *env) idle(t *testing.T, id string) []model.Message {
	t.Helper()
	e.until(t, "the turn to end", func() bool { return !e.Status(id).Running })
	if st := e.Status(id); st.Error != nil {
		t.Fatalf("Codex reported: %s", st.Error)
	}
	ms, _ := e.Messages(id)
	return ms
}

func lastReply(ms []model.Message) model.Message {
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Kind == model.AgentReply {
			return ms[i]
		}
	}
	return model.Message{}
}

func TestContractTwoThreadsCommandAndResume(t *testing.T) {
	path := contract(t)
	dir, ws := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("the secret word is pelican\n"), 0o644)

	e := openEnv(t, dir, path)
	w, _ := e.AddWorkspace(ws)
	a, _ := e.NewSession(w.ID, codex.Kind, "")
	b, _ := e.NewSession(w.ID, codex.Kind, "")
	// Both turns run at once, in one app-server.
	if err := e.Send(a.ID, "Run `cat notes.txt` in the shell, then reply with only the secret word."); err != nil {
		t.Fatal(err)
	}
	if err := e.Send(b.ID, "Reply with only the word: walrus"); err != nil {
		t.Fatal(err)
	}
	ma, mb := e.idle(t, a.ID), e.idle(t, b.ID)
	var shell *model.Message
	for i := range ma {
		if ma[i].Kind == model.ToolCall && ma[i].Tool.Name == "shell" {
			shell = &ma[i]
		}
	}
	if shell == nil || !strings.Contains(shell.Tool.Output, "pelican") {
		t.Errorf("no shell call reading the file in a:\n%+v", ma)
	}
	if r := lastReply(ma); !strings.Contains(strings.ToLower(r.Text), "pelican") {
		t.Errorf("a replied %q", r.Text)
	}
	if r := lastReply(mb); !strings.Contains(strings.ToLower(r.Text), "walrus") || strings.Contains(strings.ToLower(r.Text), "pelican") {
		t.Errorf("b replied %q", r.Text)
	}
	for _, m := range mb {
		if m.Kind == model.ToolCall {
			t.Errorf("a's tool call went to b: %+v", m)
		}
	}
	first, _ := e.Session(a.ID)
	if first.ContextUsed <= 0 || first.ContextSize <= 0 {
		t.Errorf("context usage = %d / %d", first.ContextUsed, first.ContextSize)
	}
	e.Close()

	// After a restart (a new app-server), the first message resumes the
	// thread.
	e2 := openEnv(t, dir, path)
	defer e2.Close()
	if err := e2.Send(a.ID, "What was the secret word? Reply with only the word."); err != nil {
		t.Fatal(err)
	}
	if r := lastReply(e2.idle(t, a.ID)); !strings.Contains(strings.ToLower(r.Text), "pelican") {
		t.Errorf("resumed thread forgot: %q", r.Text)
	}
	again, _ := e2.Session(a.ID)
	if again.NativeID() != first.NativeID() {
		t.Errorf("native sessions = %v, want %s still", again.NativeIDs, first.NativeID())
	}
}

func TestContractInterrupt(t *testing.T) {
	path := contract(t)
	e := openEnv(t, t.TempDir(), path)
	defer e.Close()
	w, _ := e.AddWorkspace(t.TempDir())
	s, _ := e.NewSession(w.ID, codex.Kind, "")
	if err := e.Send(s.ID, "Count from 1 to 400, one number per line, nothing else."); err != nil {
		t.Fatal(err)
	}
	e.until(t, "the reply to start", func() bool {
		ms, _ := e.Messages(s.ID)
		return len(lastReply(ms).Text) > 20
	})
	if err := e.Stop(s.ID); err != nil {
		t.Fatal(err)
	}
	ms := e.idle(t, s.ID)
	if r := lastReply(ms); r.State != model.Interrupted {
		t.Errorf("after stop: %v", r.State)
	}
	if err := e.Send(s.ID, "Reply with only: OK"); err != nil {
		t.Fatal(err)
	}
	if r := lastReply(e.idle(t, s.ID)); r.State != model.Done || !strings.Contains(r.Text, "OK") {
		t.Errorf("turn after stop = %+v", r)
	}
}

func TestContractResumeFailure(t *testing.T) {
	path := contract(t)
	a := codex.New(path)
	_, err := a.Start(context.Background(), agent.StartOptions{Workspace: t.TempDir(), ResumeID: "01a1f700-0000-7000-8000-000000000000"})
	if !errors.Is(err, agent.ErrResumeFailed) || !strings.Contains(err.Error(), "no rollout found") {
		t.Errorf("resuming a lost thread: %v", err)
	}
	t.Logf("error: %v", err)
}

// The model and the effort go with the next turn, and the thread keeps
// them, resumed too.
func TestContractModelAndEffort(t *testing.T) {
	path := contract(t)
	dir := t.TempDir()
	e := openEnv(t, dir, path)
	ms, err := e.Models(context.Background(), codex.Kind)
	if err != nil || len(ms) < 2 {
		t.Fatalf("models = %+v, %v", ms, err)
	}
	// Another model than the default, at an effort other than its default.
	m := ms[1]
	effort := ""
	for _, x := range m.Efforts {
		if x != m.DefaultEffort {
			effort = x
		}
	}
	w, _ := e.AddWorkspace(t.TempDir())
	s, _ := e.NewSession(w.ID, codex.Kind, "")
	if err := e.Send(s.ID, "Reply with just OK."); err != nil {
		t.Fatal(err)
	}
	e.idle(t, s.ID)
	if st := e.Status(s.ID); st.Model == "" {
		t.Error("Codex said nothing of its model")
	}
	if err := e.SetModel(s.ID, m.ID, effort); err != nil {
		t.Fatal(err)
	}
	if err := e.Send(s.ID, "Reply with just OK again."); err != nil {
		t.Fatal(err)
	}
	e.idle(t, s.ID)
	if st := e.Status(s.ID); st.Model != m.ID || st.Effort != effort {
		t.Errorf("after the change: %q %q, want %q %q", st.Model, st.Effort, m.ID, effort)
	}
	e.Close()

	e2 := openEnv(t, dir, path)
	defer e2.Close()
	if err := e2.Send(s.ID, "Reply with just OK once more."); err != nil {
		t.Fatal(err)
	}
	e2.idle(t, s.ID)
	if st := e2.Status(s.ID); st.Model != m.ID || st.Effort != effort {
		t.Errorf("resumed: %q %q, want %q %q", st.Model, st.Effort, m.ID, effort)
	}
}

// A file mentioned reaches Codex as its path, which it reads itself.
func TestContractFileMention(t *testing.T) {
	path := contract(t)
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("the secret word is pelican\n"), 0o644)
	e := openEnv(t, t.TempDir(), path)
	defer e.Close()
	w, _ := e.AddWorkspace(ws)
	s, _ := e.NewSession(w.ID, codex.Kind, "")
	m := model.Mention{Path: filepath.Join(ws, "notes.txt"), WorkspaceID: w.ID}
	if err := e.SendWithFiles(s.ID, "What is the secret word in the file I mention? Reply with only the word.", []model.Mention{m}); err != nil {
		t.Fatal(err)
	}
	ms := e.idle(t, s.ID)
	if r := lastReply(ms); !strings.Contains(strings.ToLower(r.Text), "pelican") {
		t.Errorf("replied %q", r.Text)
	}
}

// An attached image reaches the model, which sees it without tools
// (research/17): testdata/shapes.png is a red circle, then a blue square.
func TestContractImage(t *testing.T) {
	path := contract(t)
	data, err := os.ReadFile("testdata/shapes.png")
	if err != nil {
		t.Fatal(err)
	}
	e := openEnv(t, t.TempDir(), path)
	defer e.Close()
	w, _ := e.AddWorkspace(t.TempDir())
	s, _ := e.NewSession(w.ID, codex.Kind, "")
	a, err := e.AttachImage(s.ID, "shapes.png", data)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SendMessage(s.ID, workbench.Outgoing{Text: "Do not use any tools. Name the shapes in the image and their colors, left to right, as 'color shape, color shape'.", Attachments: []model.Attachment{a}}); err != nil {
		t.Fatal(err)
	}
	ms := e.idle(t, s.ID)
	r := strings.ToLower(lastReply(ms).Text)
	if !strings.Contains(r, "red circle") || !strings.Contains(r, "blue square") {
		t.Errorf("replied %q", r)
	}
	for _, m := range ms {
		if m.Kind == model.ToolCall {
			t.Errorf("it used %s", m.Tool.Name)
		}
	}
}
