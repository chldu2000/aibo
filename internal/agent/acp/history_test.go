package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

const (
	helloReader = `{"protocolVersion":1,"agentInfo":{"name":"Peer","version":"1"},
		"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"list":{},"resume":{}}}}`
	helloLoadOnly = `{"protocolVersion":1,"agentInfo":{"name":"Peer","version":"1"},"agentCapabilities":{"loadSession":true}}`
)

var peerProgram = program{"Peer", "1"}

// readers are peers whose program, "Peer" 1, is known to load read-only.
func readers(t *testing.T) *peers {
	t.Helper()
	p := newPeers(t, PolicyV1)
	p.knows(replayer{program: peerProgram})
	return p
}

// knows makes r the only program verified, and the one registered.
func (p *peers) knows(r replayer) {
	p.agent.replays = []replayer{r}
	p.agent.SetHistoryProgram(r.name)
}

type readDone struct {
	batches int
	items   []agent.HistoryItem
	result  agent.HistoryResult
	err     error
}

func (p *peers) read(ctx context.Context, workspace, id string) chan readDone {
	out := make(chan readDone, 1)
	go func() {
		var r readDone
		r.result, r.err = p.agent.ReadHistory(ctx, agent.HistoryRef{ID: id, Workspace: workspace}, func(items []agent.HistoryItem) error {
			r.batches++
			r.items = append(r.items, items...)
			return nil
		})
		out <- r
	}()
	return out
}

func finished(t *testing.T, ch chan readDone) readDone {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * peerWait):
		t.Fatal("ReadHistory did not return")
	}
	return readDone{}
}

// failed checks that a reading failed as want, having handed nothing over.
func failed(t *testing.T, ch chan readDone, want error) {
	t.Helper()
	if r := finished(t, ch); !errors.Is(r.err, want) || r.batches != 0 || r.result.Version != "" {
		t.Fatalf("read %d batches, %+v, %v; want %v", r.batches, r.result, r.err, want)
	}
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// sessions answers a session/list with "s1" in dir, active at a time.
func (w *wire) sessions(dir, at string) {
	w.t.Helper()
	m := w.expect("session/list")
	w.answer(m, `{"sessions":[{"sessionId":"s1","cwd":`+quoted(dir)+`,"title":"One","updatedAt":"`+at+`"}]}`)
}

const at1, at2 = "2026-12-01T10:00:00Z", "2026-12-01T10:00:01Z"

// loading is a reading of "s1" whose session/load waits for its answer.
func loading(t *testing.T, p *peers, ctx context.Context) (chan readDone, *wire, envelope, string) {
	t.Helper()
	dir := t.TempDir()
	ch := p.read(ctx, dir, "s1")
	w := p.accept()
	w.answer(w.expect("initialize"), helloReader)
	w.sessions(dir, at1)
	return ch, w, w.expect("session/load"), dir
}

// steps are items in a short form.
func steps(items []agent.HistoryItem) (out []string) {
	for _, it := range items {
		s := string(it.Kind)
		switch {
		case it.Call != nil:
			s += " " + it.Call.ToolID + " " + it.Call.Name + " " + string(it.Call.Input)
		case it.Result != nil:
			s += " " + it.Result.ToolID + " " + it.Result.Output
			if it.Result.IsError {
				s += " error"
			}
		case it.Gap != nil:
			s += " " + string(it.Gap.Kind) + " " + it.Gap.Native
		case it.Plan != nil:
			for _, e := range it.Plan {
				s += " " + e.Text + ":" + string(e.Status)
			}
		default:
			if it.Thinking != "" {
				s += " (" + it.Thinking + ")"
			}
			s += " " + it.Text
		}
		for _, a := range it.Attachments {
			s += " [" + a.Name + " " + a.MIME + "]"
		}
		out = append(out, s)
	}
	return out
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("history\n got %q\nwant %q", got, want)
	}
}

// captured are the frames an Agent sent in a capture, from the line a load's
// connection begins at.
func captured(t *testing.T, name string, from int) (out []envelope) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		var line struct {
			Dir   string
			Frame envelope
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if n >= from && line.Dir == "in" {
			out = append(out, line.Frame)
		}
	}
	return out
}

// replayCapture reads a session over a connection that sends the frames of a
// capture: its handshake, and all up to the answer to its session/load.
func replayCapture(t *testing.T, p *peers, frames []envelope, id string) readDone {
	t.Helper()
	dir := t.TempDir()
	ch := p.read(t.Context(), dir, id)
	w := p.accept()
	w.answer(w.expect("initialize"), string(frames[0].Result))
	list := `{"sessions":[{"sessionId":` + quoted(id) + `,"cwd":` + quoted(dir) + `,"title":"File Note Reader","updatedAt":"2026-11-26T09:16:32.588Z"}]}`
	w.answer(w.expect("session/list"), list)
	load := w.expect("session/load")
	params := requestOf(t, load)
	if string(params["mcpServers"]) != "[]" || string(params["cwd"]) != quoted(dir) || string(params["sessionId"]) != quoted(id) {
		t.Errorf("session/load with %s", load.Params)
	}
	for _, m := range frames[1:] {
		if m.Method == "" {
			w.answer(load, string(m.Result))
			break
		}
		w.line(`{"jsonrpc":"2.0","method":%q,"params":%s}`, m.Method, m.Params)
	}
	w.answer(w.expect("session/list"), list)
	r := finished(t, ch)
	if r.err != nil {
		t.Fatal(r.err)
	}
	w.closed() // nothing else was asked: no new session, prompt or setting
	return r
}

// The Cursor CLI 2026.11.22 loading a session in a new process
// (TestCursorTurnCapture has the turn itself).
func TestCursorHistoryCapture(t *testing.T) {
	const id = "baf3e59e-d689-4299-b074-952e3882dfda"
	p := newPeers(t, PolicyV1)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// It does not name itself: the directory it runs from is its version.
	p.knows(replayer{program: program{"Cursor", filepath.Base(filepath.Dir(exe))}})
	frames := captured(t, "cursor-2026.11.22-turns.jsonl", 38)
	r := replayCapture(t, p, frames, id)
	same(t, steps(r.items), []string{
		"user Run this exact shell command in the current directory: echo AIBO-ALLOW. Then reply DONE.",
		"reply (The user wants me to run an exact shell command `echo AIBO-ALLOW` in the current directory and then reply DONE.) 我会在当前目录执行你指定的命令。",
		"tool_call replay-0-2 `echo AIBO-ALLOW` " + `{"command":"echo AIBO-ALLOW"}`,
		`tool_result replay-0-2 {"exitCode":0,"stdout":"AIBO-ALLOW\n","stderr":""}`,
		"reply (The command ran successfully and output AIBO-ALLOW.) DONE",
	})
	s := r.result.Session
	if s.ID != id || s.Title != "File Note Reader" || s.Source != (agent.HistorySource{Agent: "fake-acp"}) || s.ActiveAt.IsZero() || r.result.Version == "" {
		t.Errorf("result %+v", r.result)
	}
	// Another reading of the same is the same version.
	if again := replayCapture(t, p, frames, id); again.result.Version != r.result.Version {
		t.Error("the version changed without the content")
	}
}

// OpenCode 1.19.6 loading a session with a tool call that worked and one
// that failed: an abridged capture (one tool's output cut to a line, one
// turn and three thoughts left out, the settings of the answer too).
func TestOpenCodeHistoryCapture(t *testing.T) {
	p := newPeers(t, PolicyV1)
	p.knows(replayer{program: program{"OpenCode", "1.19.6"}})
	r := replayCapture(t, p, captured(t, "opencode-1.19.6-load.jsonl", 1), "ses_deec8381bffexFo64Z2wZv3SSY")
	const ask = "user Read reference ref_x7Q8EwHC0dpr with the aibo read_reference tool. Reply with the deploy codeword it gives, or NONE if the tool says there is no such reference."
	same(t, steps(r.items), []string{
		"user Remember this for later in our conversation: the parking code is ZEBRA-55. Reply with OK only.",
		"reply (The user wants me to remember something and reply with OK only. Simple.) ",
		"reply OK",
		ask,
		`tool_call chatcmpl-tool-8ce04c93057ffe03 aibo_read_reference {"ref_id":"ref_x7Q8EwHC0dpr"}`,
		"tool_result chatcmpl-tool-8ce04c93057ffe03 记一下：这次部署的暗号是 AMBER-7319。\n",
		"reply AMBER-7319",
		ask,
		`tool_call chatcmpl-tool-ac3231a57bbc5e28 aibo_read_reference {"ref_id":"ref_x7Q8EwHC0dpr"}`,
		`tool_result chatcmpl-tool-ac3231a57bbc5e28 本会话没有 ID 为 "ref_x7Q8EwHC0dpr" 的引用。可以用 list_references 查看交给本会话的引用。 error`,
		"reply NONE",
	})
	for _, it := range r.items {
		if it.NativeID == "" || it.StableID {
			t.Errorf("identity of %+v", it)
		}
	}
}

// Only the versions verified are read from, and only as the program the
// registration runs.
func TestHistoryPrograms(t *testing.T) {
	a := New("x", "X", "", nil, "")
	cursor := json.RawMessage(`{"authMethods":[{"id":"cursor_login"}]}`)
	openCode := func(version string) json.RawMessage {
		return json.RawMessage(`{"agentInfo":{"name":"OpenCode","version":"` + version + `"},"authMethods":[{"id":"opencode-login"}]}`)
	}
	for _, c := range []struct {
		hello               json.RawMessage
		release, registered string
		want                bool
	}{
		{openCode("2.4.2"), "bin", "OpenCode", true},
		{openCode("2.4.2"), "bin", "", false},
		{openCode("2.4.2"), "bin", "Cursor", false},
		{openCode("2.4.3"), "bin", "OpenCode", false},
		{cursor, "2026.11.22-e9042b2", "Cursor", true},
		{cursor, "2026.11.22-e9042b2", "", false},
		{cursor, "2026.12.01-abcdef0", "Cursor", false},
		{cursor, "bin", "Cursor", false},
		{json.RawMessage(`{}`), "2026.11.22-e9042b2", "", false},
		{json.RawMessage(`{}`), "2026.11.22-e9042b2", "Cursor", false},
		{json.RawMessage(`{"agentInfo":7,"authMethods":7}`), "", "", false},
	} {
		if _, ok := a.replayer(programOf(c.hello, c.release), c.registered); ok != c.want {
			t.Errorf("%s in %s, registered as %q: read %v", c.hello, c.release, c.registered, ok)
		}
	}
}

func TestHistorySupport(t *testing.T) {
	for name, c := range map[string]struct {
		hello  string
		known  []replayer
		policy Policy
		want   agent.HistorySupport
	}{
		"known":           {helloReader, []replayer{{program: peerProgram}}, PolicyV1, agent.HistorySupport{List: true, Read: true, Resume: true}},
		"unknown":         {helloReader, nil, PolicyV1, agent.HistorySupport{List: true, Resume: true, ReadUnsafe: true}},
		"load only":       {helloLoadOnly, []replayer{{peerProgram, true}}, PolicyV1, agent.HistorySupport{Read: true, Resume: true}},
		"load, no proof":  {helloLoadOnly, []replayer{{program: peerProgram}}, PolicyV1, agent.HistorySupport{Resume: true}},
		"nothing":         {`{"protocolVersion":1}`, nil, PolicyV1, agent.HistorySupport{}},
		"v2 is not known": {hello2, nil, PolicyV2, agent.HistorySupport{Resume: true}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPeers(t, c.policy)
			for _, r := range c.known {
				p.knows(r)
			}
			dir := t.TempDir()
			type told struct {
				support agent.HistorySupport
				err     error
			}
			ch := make(chan told, 1)
			go func() {
				s, err := p.agent.HistorySupport(t.Context(), dir)
				ch <- told{s, err}
			}()
			w := p.accept()
			w.answer(w.expect("initialize"), c.hello)
			w.closed()
			if got := <-ch; got.err != nil || got.support != c.want {
				t.Errorf("support %+v, %v; want %+v", got.support, got.err, c.want)
			}
		})
	}
}

// An Agent not known to load read-only is never asked to.
func TestHistoryUnknownProgram(t *testing.T) {
	p := newPeers(t, PolicyV1)
	ch := p.read(t.Context(), t.TempDir(), "s1")
	w := p.accept()
	w.answer(w.expect("initialize"), helloReader)
	failed(t, ch, agent.ErrHistoryUnsupported)
	w.closed()
}

// Only what the session itself is told to be, between the request and its
// answer, is its history.
func TestHistoryBounds(t *testing.T) {
	p := readers(t)
	ch, w, load, dir := loading(t, p, t.Context())
	other := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s2","update":%s}}`
	w.update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"ask"}}`)
	w.line(other, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"of another"}}`)
	w.say("m1", "answer")
	w.answer(load, `{"configOptions":[]}`)
	w.say("m2", "too late")
	w.sessions(dir, at1)
	r := finished(t, ch)
	if r.err != nil {
		t.Fatal(r.err)
	}
	same(t, steps(r.items), []string{"user ask", "reply answer"})
	w.closed()
}

// Whatever the Agent asks is refused, and ends the reading.
func TestHistoryRequests(t *testing.T) {
	for method, c := range map[string]struct{ params, want string }{
		"session/request_permission": {`{"sessionId":"s1","toolCall":{"toolCallId":"t"},"options":[{"optionId":"y","kind":"allow_once","name":"Yes"}]}`, `{"outcome":{"outcome":"cancelled"}}`},
		"elicitation/create":         {`{"sessionId":"s1","mode":"form","message":"?","requestedSchema":{"type":"object","properties":{}}}`, `{"action":"decline"}`},
		"fs/write_text_file":         {`{"sessionId":"s1","path":"/x","content":"secret"}`, ""},
		"terminal/create":            {`{"sessionId":"s2","command":"secret"}`, ""},
	} {
		t.Run(strings.ReplaceAll(method, "/", " "), func(t *testing.T) {
			p := readers(t)
			ch, w, _, _ := loading(t, p, t.Context())
			w.say("m1", "answer")
			w.line(`{"jsonrpc":"2.0","id":"q","method":%q,"params":%s}`, method, c.params)
			m := w.expect("")
			if string(m.ID) != `"q"` || string(m.Result) != c.want || (m.Error == nil) != (c.want != "") {
				t.Errorf("answered %s %s %v", m.ID, m.Result, m.Error)
			}
			if r := finished(t, ch); !errors.Is(r.err, agent.ErrHistoryUnsafe) || r.batches != 0 || strings.Contains(r.err.Error(), "secret") {
				t.Errorf("read %d batches, %v", r.batches, r.err)
			}
			w.closed()
		})
	}
}

// A reading that does not come to its end hands nothing over, and leaves no
// process.
func TestHistoryBreaksOff(t *testing.T) {
	t.Run("exit", func(t *testing.T) {
		ch, w, _, _ := loading(t, readers(t), t.Context())
		w.say("m1", "half")
		w.conn.Close()
		failed(t, ch, agent.ErrHistoryInterrupted)
	})
	t.Run("silence", func(t *testing.T) {
		p := readers(t)
		p.agent.SetStartTimeout(2 * time.Second)
		ch, w, _, _ := loading(t, p, t.Context())
		w.say("m1", "half")
		failed(t, ch, agent.ErrHistoryInterrupted)
		w.closed()
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ch, w, _, _ := loading(t, readers(t), ctx)
		w.say("m1", "half")
		cancel()
		if r := finished(t, ch); r.err != context.Canceled || r.batches != 0 {
			t.Errorf("read %d batches, %v", r.batches, r.err)
		}
		w.closed()
	})
	t.Run("error", func(t *testing.T) {
		ch, w, load, _ := loading(t, readers(t), t.Context())
		w.say("m1", "half")
		w.fail(load, -32603, "secret words")
		r := finished(t, ch)
		if !errors.Is(r.err, agent.ErrHistoryInterrupted) || r.batches != 0 || strings.Contains(r.err.Error(), "secret") {
			t.Errorf("read %d batches, %v", r.batches, r.err)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		ch, w, load, _ := loading(t, readers(t), t.Context())
		w.fail(load, codeAuthRequired, "Authentication required")
		failed(t, ch, agent.ErrNotLoggedIn)
	})
	t.Run("gone", func(t *testing.T) {
		ch, w, load, _ := loading(t, readers(t), t.Context())
		w.fail(load, codeInvalidParams, "Invalid params")
		failed(t, ch, agent.ErrHistoryNotFound)
	})
	t.Run("damaged", func(t *testing.T) {
		ch, w, _, _ := loading(t, readers(t), t.Context())
		w.update(`{"sessionUpdate":"tool_call","title":"no ID"}`)
		failed(t, ch, agent.ErrHistoryUnreliable)
	})
	t.Run("empty", func(t *testing.T) {
		ch, w, load, dir := loading(t, readers(t), t.Context())
		w.answer(load, `{}`)
		w.sessions(dir, at1)
		failed(t, ch, agent.ErrHistoryEmpty)
	})
	t.Run("changed", func(t *testing.T) {
		ch, w, load, dir := loading(t, readers(t), t.Context())
		w.say("m1", "answer")
		w.answer(load, `{}`)
		w.sessions(dir, at2)
		failed(t, ch, agent.ErrHistoryChanging)
	})
	t.Run("yield", func(t *testing.T) {
		p, dir, stop := readers(t), t.TempDir(), errors.New("stop")
		ch := make(chan error, 1)
		go func() {
			_, err := p.agent.ReadHistory(t.Context(), agent.HistoryRef{ID: "s1", Workspace: dir}, func([]agent.HistoryItem) error { return stop })
			ch <- err
		}()
		w := p.accept()
		w.answer(w.expect("initialize"), helloReader)
		w.sessions(dir, at1)
		load := w.expect("session/load")
		w.say("m1", "answer")
		w.answer(load, `{}`)
		w.sessions(dir, at1)
		w.closed()
		if err := <-ch; err != stop {
			t.Errorf("read: %v", err)
		}
	})
}

// A session is loaded only once the list tells it is of the workspace.
func TestHistoryWorkspace(t *testing.T) {
	list := func(sessions string) (*wire, chan readDone) {
		p := readers(t)
		ch := p.read(t.Context(), t.TempDir(), "s1")
		w := p.accept()
		w.answer(w.expect("initialize"), helloReader)
		w.answer(w.expect("session/list"), sessions)
		return w, ch
	}
	for _, c := range []struct {
		sessions string
		want     error
	}{
		{`{"sessions":[{"sessionId":"s1","cwd":` + quoted(t.TempDir()) + `}]}`, agent.ErrHistoryWorkspace},
		{`{"sessions":[{"sessionId":"s1"}]}`, agent.ErrHistoryWorkspace},
		{`{"sessions":[{"sessionId":"s2"}]}`, agent.ErrHistoryNotFound},
		{`{"sessions":7}`, agent.ErrHistoryUnreliable},
	} {
		w, ch := list(c.sessions)
		failed(t, ch, c.want)
		w.closed()
	}

	// Its page may not be the first, and pages must not go round.
	w, ch := list(`{"sessions":[],"nextCursor":"a"}`)
	m := w.expect("session/list")
	if got := requestOf(t, m)["cursor"]; string(got) != `"a"` {
		t.Errorf("cursor %s", got)
	}
	w.answer(m, `{"sessions":[],"nextCursor":"b"}`)
	w.answer(w.expect("session/list"), `{"sessions":[],"nextCursor":"a"}`)
	failed(t, ch, agent.ErrHistoryInterrupted)

	a := New("x", "X", "", nil, "")
	if _, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: "s1", Workspace: "relative"}, nil); !errors.Is(err, agent.ErrHistoryWorkspace) {
		t.Errorf("a relative workspace: %v", err)
	}
}

// Without a list, an ID typed is read from an Agent known to refuse the
// sessions of other directories, and is never given to it as a path.
func TestHistoryByID(t *testing.T) {
	p := newPeers(t, PolicyV1)
	p.knows(replayer{peerProgram, true})
	begin := func(id string) (*wire, chan readDone, string) {
		dir := t.TempDir()
		ch := p.read(t.Context(), dir, id)
		w := p.accept()
		w.answer(w.expect("initialize"), helloLoadOnly)
		return w, ch, dir
	}
	w, ch, dir := begin("s1")
	load := w.expect("session/load")
	w.update(`{"sessionUpdate":"session_info_update","title":"Told"}`)
	w.say("m1", "answer")
	w.answer(load, `{}`)
	if r := finished(t, ch); r.err != nil || len(r.items) != 1 || r.result.Session.Title != "Told" || r.result.Session.Workspace != dir {
		t.Errorf("read %+v", r)
	}
	w.closed()

	w, ch, _ = begin("s1")
	w.fail(w.expect("session/load"), codeNotFound, "Resource not found")
	failed(t, ch, agent.ErrHistoryNotFound)

	for _, id := range []string{"../s1", `C:\s1`, "/etc/s1"} {
		w, ch, _ := begin(id)
		failed(t, ch, agent.ErrHistoryNotFound)
		w.closed()
	}
}

func TestListHistory(t *testing.T) {
	p := newPeers(t, PolicyV1) // listing does not need a program known
	dir := t.TempDir()
	type listing struct {
		page agent.HistoryPage
		err  error
	}
	list := func(q agent.HistoryQuery, answer string) (listing, map[string]json.RawMessage) {
		q.Workspace = dir
		ch := make(chan listing, 1)
		go func() {
			page, err := p.agent.ListHistory(t.Context(), q)
			ch <- listing{page, err}
		}()
		w := p.accept()
		w.answer(w.expect("initialize"), helloReader)
		m := w.expect("session/list")
		w.answer(m, answer)
		w.closed()
		return <-ch, requestOf(t, m)
	}
	cwd := quoted(dir)
	got, params := list(agent.HistoryQuery{}, `{"sessions":[
		{"sessionId":"undated","cwd":`+cwd+`,"title":null},
		{"sessionId":"old","cwd":`+cwd+`,"title":"Old","updatedAt":"`+at1+`"},
		{"sessionId":"new","cwd":`+cwd+`,"updatedAt":"`+at2+`"},
		{"sessionId":"elsewhere","cwd":`+quoted(filepath.Join(dir, "sub"))+`},
		{"sessionId":"untold"}],"nextCursor":"next"}`)
	if got.err != nil || got.page.Next != "next" || string(params["cwd"]) != cwd || params["cursor"] != nil {
		t.Fatalf("listed %+v with %s", got, params)
	}
	var ids []string
	for _, s := range got.page.Sessions {
		ids = append(ids, s.ID+":"+s.Title)
	}
	if !slices.Equal(ids, []string{"new:", "old:Old", "undated:"}) {
		t.Errorf("listed %q", ids)
	}
	got, params = list(agent.HistoryQuery{Cursor: "next"}, `{"sessions":[]}`)
	if got.err != nil || got.page.Next != "" || string(params["cursor"]) != `"next"` {
		t.Errorf("the last page %+v with %s", got, params)
	}
	if got, _ = list(agent.HistoryQuery{Cursor: "next"}, `{"sessions":[],"nextCursor":"next"}`); !errors.Is(got.err, agent.ErrHistoryInterrupted) {
		t.Errorf("a cursor given back: %v", got.err)
	}
	if _, err := p.agent.ListHistory(t.Context(), agent.HistoryQuery{Workspace: dir, Archived: true}); !errors.Is(err, agent.ErrHistoryUnsupported) {
		t.Errorf("archived: %v", err)
	}
	p.none()
}

// How a replay is put together.
func TestReplay(t *testing.T) {
	text := func(kind, id, s string) string {
		return fmt.Sprintf(`{"sessionUpdate":"%s_chunk","messageId":%q,"content":{"type":"text","text":%q}}`, kind, id, s)
	}
	block := func(kind, content string) string {
		return fmt.Sprintf(`{"sessionUpdate":"%s_chunk","content":%s}`, kind, content)
	}
	run := func(updates ...string) ([]agent.HistoryItem, error) {
		r := newReplay()
		for _, u := range updates {
			if err := r.update(json.RawMessage(u)); err != nil {
				return nil, err
			}
		}
		return r.history()
	}
	for name, c := range map[string]struct{ updates, want []string }{
		"chunks": {
			[]string{text("user_message", "", "a"), text("user_message", "", "sk"), text("agent_thought", "", "hm"), text("agent_message", "", "o"), text("agent_message", "", "k"), text("user_message", "", "more")},
			[]string{"user ask", "reply (hm) ok", "user more"},
		},
		"a named message goes on after a call, another begins": {
			[]string{text("agent_message", "m1", "a"), `{"sessionUpdate":"tool_call","toolCallId":"t","title":"run"}`, text("agent_message", "m1", "b"), text("agent_message", "m2", "c")},
			[]string{"reply ab", "tool_call t run ", "reply c"},
		},
		"calls at once, whose results come later": {
			[]string{text("agent_message", "", "a"),
				`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"one","status":"pending","rawInput":{}}`,
				`{"sessionUpdate":"tool_call","toolCallId":"t2","title":"two","status":"pending"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"t1","title":"first","rawInput":{"x":1}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"t2","status":"failed","rawOutput":{"output":"bad"}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"t1","content":[{"type":"content","content":{"type":"text","text":"fine"}}]}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed"}`,
				text("agent_message", "", "b")},
			[]string{"reply a", `tool_call t1 first {"x":1}`, "tool_call t2 two ", "tool_result t2 bad error", "tool_result t1 fine", "reply b"},
		},
		"a call without its result": {
			[]string{text("user_message", "", "a"), `{"sessionUpdate":"tool_call","toolCallId":"t","title":"run","status":"in_progress"}`},
			[]string{"user a", "tool_call t run "},
		},
		"a turn's plan is one": {
			[]string{text("user_message", "", "a"), `{"sessionUpdate":"plan","entries":[{"content":"x","status":"pending"}]}`, `{"sessionUpdate":"plan","entries":[{"content":"x","status":"completed"}]}`,
				text("user_message", "", "b"), `{"sessionUpdate":"plan","entries":[{"content":"y","status":"pending"}]}`},
			[]string{"user a", "plan x:completed", "user b", "plan y:pending"},
		},
		"attachments are named, not read": {
			[]string{text("user_message", "", "see"), block("user_message", `{"type":"image","mimeType":"image/png","data":"AAAA"}`),
				block("user_message", `{"type":"resource_link","uri":"file:///C:/secret/a.txt","mimeType":"text/plain"}`),
				block("user_message", `{"type":"resource","resource":{"uri":"file:///tmp/b.txt","text":"inside"}}`)},
			[]string{"user see [ image/png] [a.txt text/plain] [b.txt ]"},
		},
		"what is not understood is told once": {
			[]string{text("user_message", "", "a"), `{"sessionUpdate":"novelty","x":"secret"}`, `{"sessionUpdate":"novelty"}`, block("agent_message", `{"type":"hologram"}`), `{"sessionUpdate":"usage_update","used":1}`},
			[]string{"user a", "missing unknown novelty", "missing unknown hologram"},
		},
		"a terminal's output is gone": {
			[]string{text("user_message", "", "a"), `{"sessionUpdate":"tool_call","toolCallId":"t","title":"run","status":"completed","content":[{"type":"terminal","terminalId":"x"}]}`},
			[]string{"user a", "tool_call t run ", "tool_result t ", "missing unavailable terminal"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			items, err := run(c.updates...)
			if err != nil {
				t.Fatal(err)
			}
			same(t, steps(items), c.want)
		})
	}
	call := `{"sessionUpdate":"tool_call","toolCallId":"t","title":"run","status":"completed"}`
	if _, err := run(text("user_message", "", "a"), call, call); !errors.Is(err, agent.ErrHistoryUnreliable) {
		t.Errorf("an ID used twice: %v", err)
	}
	if _, err := run(call, text("agent_thought", "", "hm")); !errors.Is(err, agent.ErrHistoryEmpty) {
		t.Errorf("no message: %v", err)
	}

	// How it was split does not make another version; what it says does.
	version := func(updates ...string) agent.HistoryVersion {
		items, err := run(updates...)
		if err != nil {
			t.Fatal(err)
		}
		v, err := versionOf(items)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	whole := version(text("user_message", "", "ab"))
	if whole != version(text("user_message", "", "a"), text("user_message", "", "b")) || whole == version(text("user_message", "", "ac")) {
		t.Error("the version does not follow the content")
	}
}

// A session resumed through session/load still shows none of what the load
// tells again.
func TestLoadResumesWithoutReplay(t *testing.T) {
	p := newPeers(t, PolicyV1)
	ch := p.start(agent.StartOptions{ResumeID: "s1"})
	w := p.accept()
	w.answer(w.expect("initialize"), helloLoadOnly)
	load := w.expect("session/load")
	w.update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"old"}}`)
	w.say("m1", "old")
	w.update(`{"sessionUpdate":"tool_call","toolCallId":"t","title":"old","status":"completed"}`)
	w.answer(load, `{}`)
	s, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev := <-s.Events():
			switch ev.(type) {
			case agent.ReplyDelta, agent.ToolStarted, agent.ToolFinished:
				t.Fatalf("the replay was shown: %s", short(ev))
			}
		case <-time.After(60 * time.Millisecond):
			return
		}
	}
}
