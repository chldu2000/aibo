package acp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Who may be asked to replay a session, and what is taken for the replay.

// helloOpenCode is the handshake of a version verified, which any program
// can say.
const helloOpenCode = `{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"2.4.2"},
	"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"list":{},"resume":{}}}}`

// A program that says it is one verified is not asked to load, unless its
// registration vouches for it.
func TestHistoryNeedsRegistration(t *testing.T) {
	for name, registered := range map[string]string{"not vouched for": "", "vouched for as another": "Cursor"} {
		t.Run(name, func(t *testing.T) {
			p := newPeers(t, PolicyV1)
			p.agent.SetHistoryProgram(registered)
			ch := p.read(t.Context(), t.TempDir(), "s1")
			w := p.accept()
			w.answer(w.expect("initialize"), helloOpenCode)
			failed(t, ch, agent.ErrHistoryUnsupported)
			w.closed()
		})
	}

	support := func(p *peers, meanwhile func()) agent.HistorySupport {
		t.Helper()
		type told struct {
			support agent.HistorySupport
			err     error
		}
		dir := t.TempDir()
		ch := make(chan told, 1)
		go func() {
			s, err := p.agent.HistorySupport(t.Context(), dir)
			ch <- told{s, err}
		}()
		w := p.accept()
		hello := w.expect("initialize")
		meanwhile()
		w.answer(hello, helloOpenCode)
		got := <-ch
		if got.err != nil {
			t.Fatal(got.err)
		}
		return got.support
	}
	p := newPeers(t, PolicyV1)
	// Vouching for a command does not reach a process started before.
	if s := support(p, func() { p.agent.SetHistoryProgram("OpenCode") }); s.Read || !s.ReadUnsafe {
		t.Errorf("vouched for once it ran: %+v", s)
	}
	if s := support(p, func() {}); !s.Read || s.ReadUnsafe {
		t.Errorf("vouched for: %+v", s)
	}
	// The same command again keeps it, another does not.
	path, env := p.agent.path, p.agent.env
	p.agent.ConfigureCommand(path, nil, env)
	if p.agent.historyOf != "OpenCode" {
		t.Error("the same command lost its program")
	}
	p.agent.ConfigureCommand(path, []string{"-test.v"}, env)
	if s := support(p, func() {}); s.Read || !s.ReadUnsafe {
		t.Errorf("another command: %+v", s)
	}
}

// A session whose conversation goes on before session/load is sent is not
// loaded; what else is told of it is no part of the history.
func TestHistoryBeforeLoad(t *testing.T) {
	begin := func(t *testing.T) (chan readDone, *wire, envelope, string) {
		p, dir := readers(t), t.TempDir()
		ch := p.read(t.Context(), dir, "s1")
		w := p.accept()
		w.answer(w.expect("initialize"), helloReader)
		return ch, w, w.expect("session/list"), dir
	}
	t.Run("conversation", func(t *testing.T) {
		ch, w, _, _ := begin(t)
		w.say("m0", "early")
		failed(t, ch, agent.ErrHistoryChanging)
		w.closed()
	})
	t.Run("state", func(t *testing.T) {
		ch, w, list, dir := begin(t)
		untitled := `{"sessions":[{"sessionId":"s1","cwd":` + quoted(dir) + `}]}`
		w.update(`{"sessionUpdate":"session_info_update","title":"Early"}`)
		w.update(`{"sessionUpdate":"available_commands_update","availableCommands":[]}`)
		w.line(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s2","update":%s}}`,
			`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"of another"}}`)
		w.answer(list, untitled)
		load := w.expect("session/load")
		w.say("m1", "answer")
		w.answer(load, `{}`)
		w.answer(w.expect("session/list"), untitled)
		r := finished(t, ch)
		if r.err != nil {
			t.Fatal(r.err)
		}
		same(t, steps(r.items), []string{"reply answer"})
		if r.result.Session.Title != "" {
			t.Errorf("titled %q before it was loaded", r.result.Session.Title)
		}
		w.closed()
	})
}

// The replay begins as session/load is written, not as it waits for its turn.
func TestHistoryLoadWaitsToBeSent(t *testing.T) {
	p, dir := readers(t), t.TempDir()
	type opened struct {
		h   *reading
		err error
	}
	ch := make(chan opened, 1)
	go func() {
		h, err := p.agent.openHistory(t.Context(), dir)
		ch <- opened{h, err}
	}()
	w := p.accept()
	w.answer(w.expect("initialize"), helloReader)
	o := <-ch
	if o.err != nil {
		t.Fatal(o.err)
	}
	h := o.h
	defer h.close()
	h.expect("s1")

	h.writeLock <- struct{}{} // another message is being written
	loaded := make(chan error, 1)
	go func() { loaded <- h.load(dir) }()
	waiting := func() bool {
		h.session.mu.Lock()
		defer h.session.mu.Unlock()
		return len(h.requests) == 1
	}
	for end := time.Now().Add(peerWait); !waiting(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("session/load was not begun")
		}
	}
	w.say("m0", "early")
	select {
	case err := <-loaded:
		if !errors.Is(err, agent.ErrHistoryChanging) || errors.Is(err, context.Canceled) {
			t.Errorf("load: %v", err)
		}
	case <-time.After(peerWait):
		t.Error("what came before session/load was sent was taken for the replay")
	}
	<-h.writeLock
	h.close()
	if len(h.replay.entries) != 0 {
		t.Errorf("replayed %d entries", len(h.replay.entries))
	}
	w.closed() // session/load was never sent
}
