package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// peerEnv makes the test binary, started as codex, an app-server of the
// version it names, which lists one thread and never answers thread/read.
const peerEnv = "AIBO_TEST_CODEX_HISTORY"

func TestMain(m *testing.M) {
	if v := os.Getenv(peerEnv); v != "" {
		historyProcess(v)
		return
	}
	os.Exit(m.Run())
}

func historyProcess(version string) {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var c struct {
			ID     *int
			Method string
			Params struct{ Cwd []string }
		}
		if json.Unmarshal(sc.Bytes(), &c) != nil || c.ID == nil {
			continue
		}
		var res any
		switch c.Method {
		case "initialize":
			res = map[string]any{"userAgent": "codex/" + version + " (test)"}
		case "thread/list":
			res = map[string]any{"data": []any{nativeThread(threadA, c.Params.Cwd[0])}}
		default:
			continue
		}
		b, _ := json.Marshal(map[string]any{"id": *c.ID, "result": res})
		os.Stdout.Write(append(b, '\n'))
	}
}

const (
	threadA = "01a23e95-aa5e-7dd0-920e-6521c7e74ec5"
	threadB = "01a23e95-aa5e-7dd0-920e-6521c7e74ec6"
)

type object = map[string]any

func nativeThread(id, cwd string) object {
	return object{"id": id, "cwd": cwd, "source": "cli", "preview": "Fix the build\nplease", "name": nil, "historyMode": "paginated",
		"parentThreadId": nil, "attachedToThreadId": nil, "ephemeral": false, "createdAt": 1796346325, "updatedAt": 1796346327, "recencyAt": nil,
		"status": object{"type": "notLoaded"}, "turns": []any{}}
}

func with(o object, key string, value any) object {
	o[key] = value
	return o
}

func nativeTurn(id string, items ...any) object {
	if items == nil {
		items = []any{}
	}
	return object{"id": id, "itemsView": "full", "status": "completed", "items": items}
}

func said(kind, id, text string) object {
	if kind == "userMessage" {
		return object{"type": kind, "id": id, "content": []any{object{"type": "text", "text": text}}, "startedAtMs": 1796346327318}
	}
	return object{"type": kind, "id": id, "text": text}
}

func command(id, status string, output any) object {
	return object{"type": "commandExecution", "id": id, "command": "go test", "cwd": "/w", "status": status, "aggregatedOutput": output}
}

// nativeStore answers a history server as Codex does, from memory. A cursor
// counts the turns before the page.
type nativeStore struct {
	t      *testing.T
	srv    *server
	thread object
	turns  []any
	// answer, if set, answers instead when ok.
	answer func(method string, p object) (res any, ok bool, err error)
	// before runs ahead of an answer.
	before func(method string)

	mu     sync.Mutex
	calls  []string
	params []object
	others []string // what else was written: answers to requests
}

func newNativeStore(t *testing.T, turns ...any) *nativeStore {
	st := &nativeStore{t: t, thread: nativeThread(threadA, t.TempDir()), turns: turns}
	st.srv = &server{log: agent.Discard, sessions: map[string]*session{}, pending: map[int]chan response{}, stdin: writer(st.write),
		onIdle: func(*server) {}, exited: make(chan struct{})}
	st.srv.onlyHistory = true
	return st
}

func (st *nativeStore) write(b []byte) (int, error) {
	var c struct {
		ID     *int
		Method string
		Params object
	}
	json.Unmarshal(bytes.TrimSpace(b), &c)
	st.mu.Lock()
	defer st.mu.Unlock()
	if c.Method == "" {
		st.others = append(st.others, string(b))
		return len(b), nil
	}
	st.calls, st.params = append(st.calls, c.Method), append(st.params, c.Params)
	go func() {
		if st.before != nil {
			st.before(c.Method)
		}
		res, err := st.reply(c.Method, c.Params)
		raw, _ := json.Marshal(res)
		st.srv.mu.Lock()
		ch := st.srv.pending[*c.ID]
		delete(st.srv.pending, *c.ID)
		st.srv.mu.Unlock()
		ch <- response{result: raw, err: err}
	}()
	return len(b), nil
}

func (st *nativeStore) reply(method string, p object) (any, error) {
	if st.answer != nil {
		if res, ok, err := st.answer(method, p); ok {
			return res, err
		}
	}
	switch method {
	case "thread/read":
		return object{"thread": st.thread}, nil
	case "thread/list":
		return object{"data": []any{}}, nil
	case "thread/turns/list":
		turns := append([]any{}, st.turns...)
		if p["sortDirection"] == "desc" {
			slices.Reverse(turns)
		}
		cursor, _ := p["cursor"].(string)
		from, _ := strconv.Atoi(cursor)
		to := min(len(turns), from+int(p["limit"].(float64)))
		res := object{"data": turns[from:to], "nextCursor": nil}
		if to < len(turns) {
			res["nextCursor"] = strconv.Itoa(to)
		}
		return res, nil
	}
	st.t.Errorf("reading history called %s", method)
	return nil, &rpcError{-32601, "no"}
}

func (st *nativeStore) read(ctx context.Context) (items []agent.HistoryItem, batches int, res agent.HistoryResult, err error) {
	ref := agent.HistoryRef{ID: threadA, Workspace: st.thread["cwd"].(string)}
	res, err = st.srv.readHistory(ctx, ref, agent.Discard, func(b []agent.HistoryItem) error {
		items, batches = append(items, b...), batches+1
		return nil
	})
	return items, batches, res, err
}

// historyTold is what an item says, for comparing.
func historyTold(items []agent.HistoryItem) []string {
	var out []string
	for _, it := range items {
		s := string(it.Kind)
		switch {
		case it.Call != nil:
			s += " " + it.Call.ToolID + " " + it.Call.Name
		case it.Result != nil:
			s += " " + it.Result.ToolID + " " + it.Result.Output
		case it.Gap != nil:
			s += " " + string(it.Gap.Kind) + " " + it.Gap.Native
		default:
			s += " " + it.Text
			if it.Thinking != "" {
				s += " (" + it.Thinking + ")"
			}
			for _, a := range it.Attachments {
				s += " [" + a.Name + " " + a.MIME + "]"
			}
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

// Pages come together in their order, nothing twice, with calls that only
// read.
func TestHistoryPages(t *testing.T) {
	var turns []any
	var want []string
	for i := range 10 {
		n := strconv.Itoa(i)
		turns = append(turns, nativeTurn("turn-"+n, said("userMessage", "u"+n, "ask "+n), command("cmd-"+n, "completed", "out "+n), said("agentMessage", "msg_"+n, "reply "+n)))
		want = append(want, "user ask "+n, "tool_call cmd-"+n+" shell", "tool_result cmd-"+n+" out "+n, "reply reply "+n)
	}
	st := newNativeStore(t, turns...)
	items, batches, res, err := st.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, historyTold(items), want...)
	if batches != 3 {
		t.Errorf("%d batches", batches)
	}
	if u := items[0]; u.NativeID != "u0" || !u.StableID || u.TurnID != "turn-0" || u.At.UnixMilli() != 1796346327318 {
		t.Errorf("the first message = %+v", u)
	}
	if items[1].StableID {
		t.Error("a tool call's ID was never seen to be stable")
	}
	for i, m := range st.calls {
		switch m {
		case "thread/read":
			if st.params[i]["includeTurns"] != false {
				t.Errorf("thread/read %v", st.params[i])
			}
		case "thread/turns/list":
			if st.params[i]["itemsView"] != "full" {
				t.Errorf("thread/turns/list %v", st.params[i])
			}
		case "thread/list":
		default:
			t.Errorf("reading called %s", m)
		}
	}
	s := res.Session
	if s.ID != threadA || s.Source != (agent.HistorySource{Agent: Kind, Client: "cli"}) || s.Title != "Fix the build" || s.ActiveAt.Unix() != 1796346327 ||
		s.CreatedAt.Unix() != 1796346325 || s.Activity != agent.HistoryActivityUnknown || s.Archived {
		t.Errorf("session = %+v", s)
	}

	// The version is not of the IDs of turns and tools, which may be others the
	// next time.
	st.turns[9] = nativeTurn("another", said("userMessage", "u9", "ask 9"), command("y", "completed", "out 9"), said("agentMessage", "msg_9", "reply 9"))
	if _, _, again, err := st.read(t.Context()); err != nil || again.Version != res.Version || res.Version == "" {
		t.Errorf("version = %q, %v; want %q", again.Version, err, res.Version)
	}
	st.turns[9] = nativeTurn("turn-9", said("userMessage", "u9", "ask 9"), command("cmd-9", "completed", "changed"), said("agentMessage", "msg_9", "reply 9"))
	if _, _, again, err := st.read(t.Context()); err != nil || again.Version == res.Version {
		t.Errorf("the version did not change with the content: %v", err)
	}
}

func versionOf(t *testing.T, historyMode string, turns ...any) agent.HistoryVersion {
	t.Helper()
	st := newNativeStore(t, turns...)
	st.thread["historyMode"] = historyMode
	_, _, res, err := st.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res.Version
}

// Two calls alike whose results change places differ in nothing but in which
// ID is where: that is another version, while other IDs with the same pairs
// are not.
func TestHistoryVersionOfPairs(t *testing.T) {
	results := func(first, second string) object {
		return nativeTurn("two", command(first, "completed", "a"), command(second, "completed", "b"))
	}
	version := func(call1, call2, result1, result2 string) agent.HistoryVersion {
		return versionOf(t, "paginated",
			nativeTurn("one", said("userMessage", "u", "run it twice"), command(call1, "inProgress", nil), command(call2, "inProgress", nil)),
			results(result1, result2))
	}
	digest := func(turn object) string {
		raw, _ := json.Marshal(turn)
		d, err := turnDigest(raw)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", d)
	}
	if digest(results("exec-1", "exec-2")) != digest(results("exec-2", "exec-1")) {
		t.Fatal("the turns differ in more than their pairs")
	}
	want := version("exec-1", "exec-2", "exec-1", "exec-2")
	if version("exec-1", "exec-2", "exec-2", "exec-1") == want {
		t.Error("the version did not change with the pairs")
	}
	if version("exec-1", "exec-2", "exec-1", "exec-3") == want {
		t.Error("the version did not change with a pair undone")
	}
	if version("exec-7", "exec-8", "exec-7", "exec-8") != want {
		t.Error("the version changed with the tools' IDs alone")
	}
}

// Of the messages' IDs, only the stable ones are part of the version.
func TestHistoryVersionOfStableIDs(t *testing.T) {
	version := func(mode, id string) agent.HistoryVersion {
		return versionOf(t, mode, nativeTurn("one", said("userMessage", id, "hi")))
	}
	if version("paginated", "u1") == version("paginated", "u2") {
		t.Error("the version did not change with a stable ID")
	}
	if version("paginated", "item-1") != version("paginated", "item-2") {
		t.Error("the version changed with a counted ID")
	}
	if version("legacy", "u1") != version("legacy", "u2") {
		t.Error("the version changed with an ID the thread does not keep")
	}
}

func recordedItems(t *testing.T, name string) []any {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	for line := range bytes.Lines(b) {
		var m struct {
			Method string
			Params struct{ Item json.RawMessage }
		}
		if json.Unmarshal(line, &m) == nil && m.Method == "item/completed" {
			out = append(out, m.Params.Item)
		}
	}
	if len(out) == 0 {
		t.Fatal("no items in " + name)
	}
	return out
}

// Items as recorded read the same from a history as when they ran: the tool
// calls keep their ID, input, output and changes.
func TestHistoryOfRecordedItems(t *testing.T) {
	for _, name := range []string{"edit-0.172.0", "review-0.172.0", "sidebar-command-0.172.0", "sidebar-background-0.172.0"} {
		t.Run(name, func(t *testing.T) {
			recorded := recordedItems(t, name)
			r := newHistoryReader(agent.Discard, true)
			var raws []json.RawMessage
			live, tools := newThread(), 0
			for _, it := range recorded {
				raws = append(raws, it.(json.RawMessage))
			}
			r.readTurn(historyTurn{ID: "turn", Items: raws})
			items := r.take()
			for _, raw := range raws {
				params, _ := json.Marshal(object{"item": raw})
				for _, e := range live.handle("item/completed", params) {
					switch e := e.(type) {
					case agent.ToolFinished:
						tools++
						i := slices.IndexFunc(items, func(it agent.HistoryItem) bool { return it.Result != nil && it.Result.ToolID == e.ToolID })
						if i < 1 || items[i-1].Call == nil || items[i-1].Call.ToolID != e.ToolID {
							t.Fatalf("no call and result of %s in %q", e.ToolID, historyTold(items))
						}
						call, got := items[i-1].Call, items[i].Result
						if got.Output != e.Output || got.IsError != e.IsError || got.Declined != e.Declined || (got.ExitCode == nil) != (e.ExitCode == nil) ||
							fmt.Sprint(call.Changes) != fmt.Sprint(e.Changes) || !json.Valid(call.Input) {
							t.Errorf("%s: %+v %+v, live %+v", e.ToolID, call, got, e)
						}
					case agent.ReplyDone:
						if !slices.ContainsFunc(items, func(it agent.HistoryItem) bool {
							return it.Kind == agent.HistoryReply && it.NativeID == e.ReplyID && it.Text == e.Text
						}) {
							t.Errorf("the reply %q is missing", e.Text)
						}
					}
				}
			}
			if tools == 0 {
				t.Error("no tool was compared")
			}
			for _, it := range items {
				if it.Gap != nil {
					t.Errorf("a gap: %+v", it.Gap)
				}
			}
			if name == "review-0.172.0" {
				replies := 0
				for _, it := range items {
					if it.Kind == agent.HistoryReply {
						replies++
					}
				}
				if replies != 1 {
					t.Errorf("the findings are told %d times: %q", replies, historyTold(items))
				}
			}
		})
	}
}

// A result told pages after its call is that call's; IDs that Codex counts
// pair nothing.
func TestHistoryToolAcrossPages(t *testing.T) {
	filler := func(n int) any { return nativeTurn("filler-"+strconv.Itoa(n), said("agentMessage", "m", "…")) }
	turns := func(id string) []any {
		return []any{nativeTurn("one", command(id, "inProgress", nil)), filler(1), filler(2), filler(3), filler(4), nativeTurn("two", command(id, "completed", "ok"))}
	}
	calls := func(items []agent.HistoryItem) (out []string) {
		for _, s := range historyTold(items) {
			if strings.HasPrefix(s, "tool") {
				out = append(out, s)
			}
		}
		return out
	}
	items, _, _, err := newNativeStore(t, turns("exec-1")...).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, calls(items), "tool_call exec-1 shell", "tool_result exec-1 ok")

	items, _, _, err = newNativeStore(t, turns("item-1")...).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, calls(items), "tool_call item-1 shell", "tool_call two/item-1 shell", "tool_result two/item-1 ok")

	// The same ID with another command is another call.
	other := command("exec-1", "completed", "ok")
	other["command"] = "go vet"
	items, _, _, err = newNativeStore(t, nativeTurn("one", said("agentMessage", "m", "…"), command("exec-1", "inProgress", nil)), nativeTurn("two", other)).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, calls(items), "tool_call exec-1 shell", "tool_call two/exec-1 shell", "tool_result two/exec-1 ok")
}

func TestHistoryItems(t *testing.T) {
	st := newNativeStore(t,
		nativeTurn("one",
			object{"type": "userMessage", "id": "item-1", "content": []any{
				object{"type": "text", "text": "look"}, object{"type": "localImage", "path": `C:\secret\shot.PNG`},
				object{"type": "image", "url": "data:image/webp;base64,AAAA"}, object{"type": "mention", "name": "a.go", "path": "/w/a.go"}, object{"type": "hologram"}}},
			object{"type": "reasoning", "id": "r1", "summary": []any{"think"}, "content": []any{}},
			said("agentMessage", "item-2", "seen"),
			said("plan", "p", "# Plan"),
			object{"type": "contextCompaction", "id": "c"},
			object{"type": "functionCallOutput", "id": "f", "name": "lookup", "namespace": "db", "output": []any{object{"type": "input_text", "text": "row"}, object{"type": "input_image", "image_url": "x"}}},
			object{"type": "imageView", "id": "v", "path": "/w/a.png"},
			object{"type": "imageGeneration", "id": "g", "status": "completed", "result": "AAAA", "savedPath": "/tmp/new.png"},
			object{"type": "sleep", "id": "s", "durationMs": 5},
			object{"type": "teleport", "id": "t", "secret": "words"},
			object{"type": "mcpToolCall", "id": "x", "server": "docs", "tool": "find", "arguments": object{"q": 1}, "status": "failed", "error": object{"message": "no"}},
		),
		nativeTurn("two",
			object{"type": "exitedReviewMode", "id": "e", "review": "findings"},
			object{"type": "reasoning", "id": "r2", "content": []any{"alone"}},
		),
	)
	items, _, _, err := st.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, historyTold(items),
		"user look [shot.PNG image/png] [ image/webp] [a.go ]",
		"missing unknown userMessage/hologram",
		"reply seen (think)",
		"reply # Plan",
		"compaction",
		"tool_call f db.lookup", "tool_result f row", "missing unavailable functionCallOutput/input_image",
		"tool_call v view_image", "tool_result v",
		"reply  [new.png image/png]",
		"missing unknown teleport",
		"tool_call x docs.find", "tool_result x no",
		"reply findings (alone)",
	)
	if items[0].StableID {
		t.Error("a counted ID is not stable")
	}
}

// A compaction with nothing before it hides what there was.
func TestHistoryCompactedAway(t *testing.T) {
	items, _, _, err := newNativeStore(t, nativeTurn("one", object{"type": "contextCompaction", "id": "c"}, said("userMessage", "u", "go on"))).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, historyTold(items), "missing compacted", "compaction", "user go on")
}

func TestHistoryFailures(t *testing.T) {
	turns := func(n int) (out []any) {
		for i := range n {
			out = append(out, nativeTurn("turn-"+strconv.Itoa(i), said("agentMessage", "m", "reply")))
		}
		return out
	}
	page := func(next any, turns ...any) any { return object{"data": turns, "nextCursor": next} }
	onPage := func(res any, err error) func(string, object) (any, bool, error) {
		return func(m string, p object) (any, bool, error) {
			return res, m == "thread/turns/list" && p["cursor"] != nil, err
		}
	}
	onRead := func(err error) func(string, object) (any, bool, error) {
		return func(m string, _ object) (any, bool, error) { return nil, m == "thread/read", err }
	}
	summary := with(nativeTurn("late", said("agentMessage", "m", "reply")), "itemsView", "summary")
	for name, c := range map[string]struct {
		thread object // changes to it
		turns  []any
		answer func(string, object) (any, bool, error)
		want   error
	}{
		"no such thread":     {answer: onRead(&rpcError{-32600, "secret"}), want: agent.ErrHistoryNotFound},
		"unknown method":     {answer: onRead(&rpcError{-32601, "secret"}), want: agent.ErrHistoryUnsupported},
		"another directory":  {thread: object{"cwd": os.TempDir()}, want: agent.ErrHistoryWorkspace},
		"no directory":       {thread: object{"cwd": ""}, want: agent.ErrHistoryWorkspace},
		"a subagent":         {thread: object{"parentThreadId": threadB}, want: agent.ErrHistoryUnsupported},
		"a subagent's kind":  {thread: object{"source": object{"subAgent": "review"}}, want: agent.ErrHistoryUnsupported},
		"another thread":     {thread: object{"id": threadB}, want: agent.ErrHistoryUnreliable},
		"empty":              {want: agent.ErrHistoryEmpty},
		"no messages":        {turns: []any{nativeTurn("one", command("c", "completed", "out"))}, want: agent.ErrHistoryEmpty},
		"the same cursor":    {turns: turns(9), answer: onPage(page("4", turns(6)[5]), nil), want: agent.ErrHistoryInterrupted},
		"the same turn":      {turns: turns(9), answer: onPage(page(nil, turns(1)[0]), nil), want: agent.ErrHistoryInterrupted},
		"broken off":         {turns: turns(9), answer: onPage(nil, fmt.Errorf("%w: secret", agent.ErrClosed)), want: agent.ErrHistoryInterrupted},
		"an error of a page": {turns: turns(9), answer: onPage(nil, &rpcError{-32603, "secret"}), want: agent.ErrHistoryInterrupted},
		"a summary":          {turns: turns(9), answer: onPage(page(nil, summary), nil), want: agent.ErrHistoryUnreliable},
		"no turns told":      {turns: turns(9), answer: onPage(object{}, nil), want: agent.ErrHistoryUnreliable},
		"another form":       {turns: turns(9), answer: onPage(object{"data": "secret"}, nil), want: agent.ErrHistoryUnreliable},
	} {
		t.Run(name, func(t *testing.T) {
			st := newNativeStore(t, c.turns...)
			st.answer = c.answer
			ws := st.thread["cwd"].(string)
			for k, v := range c.thread {
				st.thread[k] = v
			}
			batches := 0
			_, err := st.srv.readHistory(t.Context(), agent.HistoryRef{ID: threadA, Workspace: ws}, agent.Discard, func([]agent.HistoryItem) error { batches++; return nil })
			if !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the error quotes Codex: %v", err)
			}
			if len(c.turns) == 0 && batches > 0 {
				t.Error("something was handed out")
			}
		})
	}
}

func TestHistoryChanges(t *testing.T) {
	// A turn is added, or the last one goes on, between the pages and the end.
	for name, change := range map[string]func(st *nativeStore){
		"added": func(st *nativeStore) {
			st.turns = append(st.turns, nativeTurn("two", said("agentMessage", "m", "more")))
		},
		"goes on": func(st *nativeStore) {
			st.turns = []any{nativeTurn("one", said("userMessage", "u", "hi"), said("agentMessage", "m", "more"))}
		},
		"touched": func(st *nativeStore) { st.thread["updatedAt"] = 1796346399 },
	} {
		st := newNativeStore(t, nativeTurn("one", said("userMessage", "u", "hi")))
		reads := 0
		st.before = func(method string) {
			if method == "thread/read" {
				if reads++; reads == 2 {
					change(st)
				}
			}
		}
		if _, _, _, err := st.read(t.Context()); !errors.Is(err, agent.ErrHistoryChanging) {
			t.Errorf("%s: %v", name, err)
		}
	}
	running := newNativeStore(t, with(nativeTurn("one", said("userMessage", "u", "hi")), "status", "inProgress"))
	if _, _, res, err := running.read(t.Context()); err != nil || res.Session.Activity != agent.HistoryRunning {
		t.Errorf("running: %+v, %v", res.Session, err)
	}
	archived := newNativeStore(t, nativeTurn("one", said("userMessage", "u", "hi")))
	archived.answer = func(m string, p object) (any, bool, error) {
		return object{"data": []any{archived.thread}}, m == "thread/list" && p["archived"] == true, nil
	}
	if _, _, res, err := archived.read(t.Context()); err != nil || !res.Session.Archived {
		t.Errorf("archived: %+v, %v", res.Session, err)
	}
}

// Whatever Codex asks for while its history is read is refused, and the
// reading fails.
func TestHistoryRefusesRequests(t *testing.T) {
	for _, method := range []string{askCommand, askFileChange, askElicitation, askUserInput, "item/permissions/requestApproval"} {
		st := newNativeStore(t, nativeTurn("one", said("userMessage", "u", "hi")))
		st.before = func(m string) {
			if m == "thread/turns/list" {
				st.srv.request(json.RawMessage(`7`), method, json.RawMessage(`{"threadId":"`+threadA+`"}`))
			}
		}
		items, _, _, err := st.read(t.Context())
		if !errors.Is(err, agent.ErrHistoryUnsafe) || len(items) > 0 {
			t.Errorf("%s: %v, %d items", method, err, len(items))
		}
		st.mu.Lock()
		if len(st.others) != 1 || !strings.Contains(st.others[0], `"error"`) {
			t.Errorf("%s was answered %q", method, st.others)
		}
		st.mu.Unlock()
	}
}

func TestHistoryStops(t *testing.T) {
	st := newNativeStore(t, nativeTurn("one", said("userMessage", "u", "hi")))
	ref := agent.HistoryRef{ID: threadA, Workspace: st.thread["cwd"].(string)}
	stop := errors.New("enough")
	if _, err := st.srv.readHistory(t.Context(), ref, agent.Discard, func([]agent.HistoryItem) error { return stop }); err != stop {
		t.Errorf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := st.srv.readHistory(ctx, ref, agent.Discard, func([]agent.HistoryItem) error { cancel(); return nil }); err != context.Canceled {
		t.Errorf("canceled: %v", err)
	}
}

// Threads of other directories, of subagents and without a place are left
// out; the archived ones come after the others, when asked for.
func TestListHistory(t *testing.T) {
	st := newNativeStore(t)
	ws := st.thread["cwd"].(string)
	pages := map[string]any{
		"false": object{"nextCursor": "n1", "data": []any{
			with(nativeThread(threadA, ws), "name", "Build"),
			nativeThread(threadB, os.TempDir()), nativeThread(threadB, ""), nativeThread("../escape", ws),
			with(nativeThread(threadB, ws), "parentThreadId", threadA), with(nativeThread(threadB, ws), "source", object{"subAgent": object{"other": "x"}}),
			with(nativeThread(threadB, ws), "ephemeral", true), with(nativeThread(threadB, ws), "attachedToThreadId", threadA)}},
		"false n1": object{"nextCursor": nil, "data": []any{}},
		"true":     object{"data": []any{with(nativeThread(threadB, ws), "source", object{"custom": "ide"})}},
	}
	st.answer = func(m string, p object) (any, bool, error) {
		key := fmt.Sprint(p["archived"])
		if c, ok := p["cursor"]; ok {
			key += " " + c.(string)
		}
		return pages[key], m == "thread/list", nil
	}
	list := func(q agent.HistoryQuery) (agent.HistoryPage, error) {
		q.Workspace = ws
		at, err := historyCursorOf(q)
		if err != nil {
			return agent.HistoryPage{}, err
		}
		return st.srv.listHistory(t.Context(), q, at)
	}
	q := agent.HistoryQuery{Archived: true, Limit: 5}
	first, err := list(q)
	if err != nil || len(first.Sessions) != 1 || first.Next == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if s := first.Sessions[0]; s.ID != threadA || s.Title != "Build" || s.Workspace != ws || s.Archived {
		t.Errorf("session = %+v", s)
	}
	p := st.params[0]
	if dirs, _ := p["cwd"].([]any); len(dirs) == 0 || dirs[0] != ws || p["limit"] != 5.0 || fmt.Sprint(p["modelProviders"]) != "[]" {
		t.Errorf("params = %v", p)
	}
	q.Cursor = first.Next
	second, err := list(q)
	if err != nil || len(second.Sessions) != 0 || second.Next == "" {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	q.Cursor = second.Next
	third, err := list(q)
	if err != nil || len(third.Sessions) != 1 || third.Next != "" || !third.Sessions[0].Archived || third.Sessions[0].Source.Client != "ide" {
		t.Fatalf("archived page = %+v, %v", third, err)
	}
	// Without the archived ones the second page is the last, and their cursor
	// is of another query.
	if page, err := list(agent.HistoryQuery{Cursor: first.Next}); err != nil || page.Next != "" {
		t.Errorf("last page = %+v, %v", page, err)
	}
	for _, c := range []agent.HistoryCursor{second.Next, "junk", "{}"} {
		if _, err := list(agent.HistoryQuery{Cursor: c}); !errors.Is(err, agent.ErrHistoryInterrupted) {
			t.Errorf("cursor %q: %v", c, err)
		}
	}
	pages["false n1"] = object{"nextCursor": "n1", "data": []any{}}
	if _, err := list(agent.HistoryQuery{Cursor: first.Next}); !errors.Is(err, agent.ErrHistoryInterrupted) {
		t.Errorf("a repeated cursor: %v", err)
	}
}

func TestReadsHistory(t *testing.T) {
	for v, want := range map[string]bool{"0.172.0": true, "0.180.0": true, "0.181.0-alpha.2": true, "1.0.0": true, "0.171.9": false, "0.0.0": false, "": false, "next": false} {
		if readsHistory(v) != want {
			t.Errorf("readsHistory(%q) = %v", v, !want)
		}
	}
}

// What is no ID, as a path, starts no process.
func TestHistoryTakesNoPath(t *testing.T) {
	a := New("")
	ws := t.TempDir()
	for _, id := range []string{"", "../x", ws, threadA + "/..", `C:\x.jsonl`} {
		if _, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: id, Workspace: ws}, nil); !errors.Is(err, agent.ErrHistoryNotFound) {
			t.Errorf("ID %q: %v", id, err)
		}
	}
	if _, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: threadA, Workspace: "w"}, nil); !errors.Is(err, agent.ErrHistoryWorkspace) {
		t.Errorf("a relative workspace: %v", err)
	}
	if _, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: threadA, Workspace: ws}, nil); !errors.Is(err, agent.ErrNotFound) {
		t.Errorf("without codex: %v", err)
	}
}

// The app-server that reads is of its own, and gone when a call returns.
func TestHistoryProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, ws := New(exe), t.TempDir()
	a.Configure(exe, []string{peerEnv + "=0.180.0"})
	if sup, err := a.HistorySupport(t.Context(), ws); err != nil || sup != (agent.HistorySupport{List: true, Archived: true, Read: true, Resume: true}) {
		t.Errorf("support = %+v, %v", sup, err)
	}
	if page, err := a.ListHistory(t.Context(), agent.HistoryQuery{Workspace: ws}); err != nil || len(page.Sessions) != 1 || page.Next != "" {
		t.Errorf("list = %+v, %v", page, err)
	}
	if a.srv != nil {
		t.Error("the sessions' app-server was used")
	}
	// thread/read is never answered.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := a.ReadHistory(ctx, agent.HistoryRef{ID: threadA, Workspace: ws}, nil); err != context.DeadlineExceeded {
		t.Errorf("read = %v", err)
	}
	ended, end := context.WithCancel(t.Context())
	srv, err := a.openHistory(ended)
	if err != nil {
		t.Fatal(err)
	}
	end()
	srv.finish(ended)
	select {
	case <-srv.exited:
	default:
		t.Error("the app-server is still there")
	}

	a.Configure(exe, []string{peerEnv + "=0.171.0"})
	if sup, err := a.HistorySupport(t.Context(), ws); err != nil || sup != (agent.HistorySupport{}) {
		t.Errorf("support of an old codex = %+v, %v", sup, err)
	}
	if _, err := a.ListHistory(t.Context(), agent.HistoryQuery{Workspace: ws}); !errors.Is(err, agent.ErrHistoryUnsupported) {
		t.Errorf("list of an old codex: %v", err)
	}
}
