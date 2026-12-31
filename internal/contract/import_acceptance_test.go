package contract

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/agent/codex"
	"github.com/chldu2000/aibo/internal/agent/fake"
	registry "github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// Importing the sessions of the installed Agents, end to end: made outside,
// imported, read and referenced offline, gone on with in aibo, then outside,
// and added to twice. Off unless AIBO_CONTRACT=1: each Agent runs four tiny
// turns online, all in a temporary folder.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run ContractImport -v -timeout 30m
//
// "Outside" is another data directory of aibo's, with processes of its own:
// the workbench under test knows nothing of it. It is not the Agent's own
// terminal interface. A skipped test shows nothing: its reason says what was
// missing.

func TestContractImportClaude(t *testing.T) { importLoop(t, installed(t, claude.Kind), "haiku") }

func TestContractImportCodex(t *testing.T) { importLoop(t, installed(t, codex.Kind), "") }

// AIBO_OPENCODE is the executable, when it is not the one on PATH. Its data
// is the test's own.
func TestContractImportOpenCode(t *testing.T) {
	if os.Getenv("AIBO_CONTRACT") == "1" {
		for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
			t.Setenv(key, t.TempDir())
		}
		t.Setenv("OPENCODE_DISABLE_AUTOUPDATE", "1")
	}
	importLoop(t, installed(t, registry.OpenCode), "")
}

func TestContractImportCursor(t *testing.T) {
	cursor(t) // keeps the user's own settings out of it
	importLoop(t, installed(t, registry.Cursor), "")
}

// installed returns how to get a new adapter of an Agent on this machine,
// sharing no process with those before.
func installed(t *testing.T, kind agent.Kind) func() agent.Agent {
	t.Helper()
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real Agents")
	}
	fresh := func() agent.Agent {
		t.Helper()
		r := registry.New(registry.Options{})
		if path := os.Getenv("AIBO_OPENCODE"); kind == registry.OpenCode && path != "" {
			r.SetPath(t.Context(), kind, path)
		} else {
			r.Check(t.Context(), kind)
		}
		switch st := r.Status(kind); st.State {
		case registry.Ready:
			t.Logf("%s %s", st.Name, st.Version)
		case registry.NotInstalled:
			t.Skipf("%s is not installed", kind)
		case registry.NotLoggedIn:
			t.Skipf("%s is signed out", kind)
		default:
			t.Fatalf("%s is unusable: %+v", kind, st)
		}
		for _, a := range r.Agents() {
			if a.Kind() == kind {
				return a
			}
		}
		t.Fatalf("no adapter of %s", kind)
		return nil
	}
	return fresh
}

// importLoop is the whole way of one session. fresh gives its Agent.
func importLoop(t *testing.T, fresh func() agent.Agent, modelID string) {
	const code = "amber-otter-59"
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("code: "+code+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := fresh()
	kind := first.Kind()
	provider, ok := agent.HistoryOf(first)
	if !ok {
		t.Fatalf("%s has no history", kind)
	}
	support, err := provider.HistorySupport(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("support %+v", support)
	if !support.Read || !support.List || !support.Resume {
		t.Skipf("this version cannot be verified: support %+v", support)
	}

	var e *env
	closeEnv := func() {
		t.Helper()
		if e == nil {
			return
		}
		old := e
		e = nil
		if err := old.Close(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { closeEnv() })
	reopen := func(dir string, as ...agent.Agent) {
		t.Helper()
		closeEnv()
		e = openEnv(t, dir, as)
	}

	// Outside.
	outside, data := t.TempDir(), t.TempDir()
	reopen(outside, first)
	space, err := e.AddWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	made, err := e.NewSession(space.ID, kind, modelID)
	if err != nil {
		t.Fatal(err)
	}
	reply := importTurn(e, made.ID, "Read the file note.txt in the current directory with one of your tools. Then reply with only the code it has.")
	if !strings.Contains(reply, code) {
		t.Fatalf("the Agent did not read the file: %q", reply)
	}
	made, _ = e.Session(made.ID)
	native := made.NativeID()

	// Imported.
	reopen(data, fresh())
	if space, err = e.AddWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	p := findNative(e, workbench.HistoryChoice{WorkspaceID: space.ID, Agent: kind}, native)
	pick, err := p.Confirm(false)
	if err != nil {
		t.Fatal(err)
	}
	got := e.ImportHistory(t.Context(), []workbench.HistoryPick{pick, pick}, nil)
	if got[0].Outcome != workbench.HistoryImported || got[1].Outcome != workbench.HistoryExisting || got[1].SessionID != got[0].SessionID {
		t.Fatalf("results = %+v", got)
	}
	id := got[0].SessionID

	// Offline: only a fake Agent is there, to be given the reference.
	reader := fake.New(func(_ context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		emit(agent.ReplyDone{ReplyID: "r", Text: "Read."})
	})
	reopen(data, reader)
	imported := messagesOf(e, id)
	results := 0
	for _, m := range imported {
		if m.Tool != nil && m.Tool.Done {
			results++
			t.Logf("tool %q: %d bytes, has the code: %v", m.Tool.Name, len(m.Tool.Output), strings.Contains(m.Tool.Output, code))
		}
	}
	if text := strings.Join(linesOf(imported), "\n"); results == 0 || !strings.Contains(text, code) {
		t.Errorf("%d tool results, messages:\n%s", results, text)
	}
	target, err := e.NewSession(space.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := e.ReferenceSession(id, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	readRef := func() string {
		t.Helper()
		importTurn(e, target.ID, "Read it.")
		starts := reader.Starts()
		text, isErr, err := fake.CallTool(t.Context(), starts[len(starts)-1].MCP, "read_reference", map[string]any{"ref_id": ref.ID, "include_tools": true})
		if err != nil || isErr {
			t.Fatalf("read_reference: %s, %v", text, err)
		}
		return text
	}
	body := readRef()
	if !strings.Contains(body, code) {
		t.Errorf("the reference lacks the code:\n%s", body)
	}

	// Gone on with in aibo, in the same native session.
	reopen(data, fresh())
	if reply := importTurn(e, id, "Use no tools. What was the code in note.txt? Reply with only the code."); !strings.Contains(reply, code) {
		t.Errorf("the Agent lost the context: %q", reply)
	}
	compared(e, id, workbench.HistoryCurrent) // the turn is aibo's own
	sameNative(e, id, native)
	before := messagesOf(e, id)
	if !slices.Equal(linesOf(before[:len(imported)]), linesOf(imported)) {
		t.Error("going on changed the messages imported")
	}

	// Two turns outside.
	reopen(outside, fresh())
	asks := []string{"Use no tools. Reply with only the word: pelican", "Use no tools. Reply with only the word: walrus"}
	for _, ask := range asks {
		importTurn(e, made.ID, ask)
	}
	sameNative(e, made.ID, native)

	// Added, once.
	reopen(data, fresh(), reader)
	c := compared(e, id, workbench.HistoryAdded)
	added, err := e.AppendHistory(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	after := messagesOf(e, id)
	if len(after) < len(before) || !slices.Equal(linesOf(after[:len(before)]), linesOf(before)) {
		t.Fatalf("the messages before changed:\n%s\nwere:\n%s", strings.Join(linesOf(after), "\n"), strings.Join(linesOf(before), "\n"))
	}
	var users []string
	for _, m := range after[len(before):] {
		if m.Kind == model.UserMessage {
			users = append(users, m.Text)
		}
	}
	if !slices.Equal(users, asks) {
		t.Errorf("added the user's messages %q, want %q", users, asks)
	}
	compared(e, id, workbench.HistoryCurrent)
	if n := len(messagesOf(e, id)); n != len(after) {
		t.Errorf("%d messages after the second check, %d before", n, len(after))
	}
	sameNative(e, id, native)
	sameRef := func() {
		t.Helper()
		if now, ok := e.Reference(ref.ID); !ok || now.From != ref.From || now.To != ref.To || now.Brief != ref.Brief {
			t.Errorf("reference = %+v, was %+v", now, ref)
		}
	}
	sameRef()

	// Offline again, as when the reference was first read: the text names the
	// source Agent by its adapter, or by its kind when there is none. All else
	// alike, only adding and starting anew could have changed it.
	reopen(data, reader)
	sameRef()
	if now := readRef(); now != body {
		t.Errorf("the reference reads:\n%s\nand read:\n%s", now, body)
	}
	t.Logf("imported %d messages, %d after a turn in aibo, added %d–%d", len(imported), len(before), added.From, added.To)
}

// importTurn runs a turn, allowing once whatever is asked for, and returns
// what the Agent said in it.
func importTurn(e *env, id, text string) string {
	e.t.Helper()
	before := len(messagesOf(e, id))
	e.run(id, text, agent.AllowOnce)
	if st := e.Status(id); st.Error != nil || st.ResumeFailed != nil {
		e.t.Fatalf("%q failed: %v %v", text, st.Error, st.ResumeFailed)
	}
	var out []string
	for _, m := range messagesOf(e, id)[before:] {
		if m.Kind == model.AgentReply {
			out = append(out, m.Text)
		}
	}
	return strings.Join(out, "\n")
}

func messagesOf(e *env, id string) []model.Message {
	e.t.Helper()
	ms, err := e.Messages(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return ms
}

// linesOf is what must stay of messages: their numbers and what they say.
func linesOf(ms []model.Message) []string {
	var out []string
	for _, m := range ms {
		line := fmt.Sprintf("#%d %s %s %q", m.Seq, m.Kind, m.State, m.Text)
		if m.Tool != nil {
			line += fmt.Sprintf(" %s %s %q", m.Tool.Name, m.Tool.Input, m.Tool.Output)
		}
		out = append(out, line)
	}
	return out
}

func sameNative(e *env, id, native string) {
	e.t.Helper()
	if s, _ := e.Session(id); !slices.Equal(s.NativeIDs, []string{native}) {
		e.t.Errorf("the native sessions are %q, not only the one it began with", s.NativeIDs)
	}
}

// findNative lists the source until it has the native session, and previews
// it.
func findNative(e *env, c workbench.HistoryChoice, native string) *workbench.HistoryPreview {
	e.t.Helper()
	changes := make(chan struct{}, 1)
	d := e.DiscoverHistory(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	})
	defer d.Close()
	settled := func() workbench.HistoryState {
		e.t.Helper()
		guard := time.After(4 * time.Minute)
		for {
			if st := d.State(); !st.Loading && !st.Preview.Loading {
				return st
			}
			select {
			case <-changes:
			case <-guard:
				e.t.Fatal("the source never answered")
			}
		}
	}
	listed := func(st workbench.HistoryState) bool {
		return slices.ContainsFunc(st.Candidates, func(c workbench.HistoryCandidate) bool { return c.Session.ID == native })
	}
	d.Select(c)
	st := settled()
	for st.Err == nil && st.More && !listed(st) {
		d.More()
		st = settled()
	}
	if st.Err != nil {
		e.t.Fatal(st.Err)
	}
	if !listed(st) {
		e.t.Errorf("the session is not among the %d listed", len(st.Candidates))
	}
	d.Preview(native)
	p := settled().Preview
	if p.Err != nil || p.Result == nil {
		e.t.Fatalf("no preview: %v", p.Err)
	}
	return p.Result
}

// compared checks the session until the outcome is the one wanted: an Agent
// may write a turn down some time after it ended.
func compared(e *env, id string, want workbench.HistoryCheckOutcome) *workbench.HistoryCheck {
	e.t.Helper()
	for end := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		c, err := e.CheckHistory(e.t.Context(), id)
		if err == nil && c.Outcome == want {
			return c
		}
		if time.Now().Before(end) {
			continue
		}
		if err != nil {
			e.t.Fatalf("not compared: %v", err)
		}
		e.t.Fatalf("the check found %s (%v), %d new messages, not %s", c.Outcome, c.Err, c.Total, want)
	}
}
