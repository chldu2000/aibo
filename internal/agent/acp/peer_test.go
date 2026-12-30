package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// A scripted ACP peer: the Agent's process is this test binary, which only
// passes its stdio on to the test (relay), so that the test speaks for the
// Agent line by line, over a real process and its pipes, in the order it
// wants. Every process started is one connection the test accepts.

// relay is the peer's process.
func relay(addr string) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	go func() {
		io.Copy(conn, os.Stdin)
		conn.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(os.Stdout, conn) // the test hanging up is the process ending
}

const peerWait = 5 * time.Second

type peers struct {
	t     *testing.T
	agent *Agent
	ln    net.Listener
}

func newPeers(t *testing.T, policy Policy) *peers {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := New("fake-acp", "Fake ACP", exe, nil, "")
	a.Configure(exe, []string{"AIBO_ACP_PEER=" + ln.Addr().String()})
	a.SetPolicy(policy)
	return &peers{t: t, agent: a, ln: ln}
}

// accept is the next process aibo started.
func (p *peers) accept() *wire {
	p.t.Helper()
	p.ln.(*net.TCPListener).SetDeadline(time.Now().Add(peerWait))
	conn, err := p.ln.Accept()
	if err != nil {
		p.t.Fatal("no ACP process was started: ", err)
	}
	w := &wire{t: p.t, conn: conn, got: make(chan envelope, 64)}
	p.t.Cleanup(func() { conn.Close() })
	go func() {
		defer close(w.got)
		defer conn.Close() // its stdin closed, the Agent goes
		sc := bufio.NewScanner(conn)
		sc.Buffer(nil, 32<<20)
		for sc.Scan() {
			var m envelope
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if m.Method == "session/close" {
				// Answered at once, for the tests not to wait as they end.
				fmt.Fprintf(conn, `{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", m.ID)
			}
			w.got <- m
		}
	}()
	return w
}

// none checks that aibo starts no other process.
func (p *peers) none() {
	p.t.Helper()
	p.ln.(*net.TCPListener).SetDeadline(time.Now().Add(300 * time.Millisecond))
	if conn, err := p.ln.Accept(); err == nil {
		conn.Close()
		p.t.Error("another ACP process was started")
	}
}

// wire is one process, as the Agent sees it.
type wire struct {
	t    *testing.T
	conn net.Conn
	got  chan envelope
}

// expect is the next message, which must be of method, "" for an answer.
func (w *wire) expect(method string) envelope {
	w.t.Helper()
	select {
	case m, ok := <-w.got:
		if !ok {
			w.t.Fatalf("the connection closed before %q", method)
		}
		if m.Method != method {
			w.t.Fatalf("got %q (%s%s), want %q", m.Method, m.Params, m.Result, method)
		}
		return m
	case <-time.After(peerWait):
		w.t.Fatalf("no %q came", method)
	}
	return envelope{}
}

// closed checks that aibo ended the connection without another message.
func (w *wire) closed() {
	w.t.Helper()
	select {
	case m, ok := <-w.got:
		if ok {
			w.t.Errorf("got %q after the handshake", m.Method)
		}
	case <-time.After(peerWait):
		w.t.Error("the connection stayed open")
	}
}

func (w *wire) line(format string, args ...any) {
	w.t.Helper()
	if _, err := io.WriteString(w.conn, strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")+"\n"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *wire) answer(m envelope, result string) {
	w.t.Helper()
	w.line(`{"jsonrpc":"2.0","id":%s,"result":%s}`, m.ID, result)
}

func (w *wire) fail(m envelope, code int, message string) {
	w.t.Helper()
	w.line(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%q}}`, m.ID, code, message)
}

// update sends a session/update of the session "s1".
func (w *wire) update(update string) {
	w.t.Helper()
	w.line(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":%s}}`, update)
}

func (w *wire) state(state string) {
	w.t.Helper()
	w.update(`{"sessionUpdate":"state_update","state":"` + state + `"}`)
}

func (w *wire) idle(stop string) {
	w.t.Helper()
	w.update(`{"sessionUpdate":"state_update","state":"idle","stopReason":"` + stop + `"}`)
}

func (w *wire) echo(message string) {
	w.t.Helper()
	w.update(`{"sessionUpdate":"user_message","messageId":"` + message + `","content":[{"type":"text","text":"echo"}]}`)
}

func (w *wire) say(message, text string) {
	w.t.Helper()
	w.update(fmt.Sprintf(`{"sessionUpdate":"agent_message_chunk","messageId":%q,"content":{"type":"text","text":%q}}`, message, text))
}

const (
	hello2 = `{"protocolVersion":2,"info":{"name":"peer","version":"1"},"authMethods":[],
		"capabilities":{"session":{"prompt":{"image":{}},"mcp":{"http":{},"stdio":{}},"delete":{}}}}`
	hello1 = `{"protocolVersion":1,"authMethods":[],"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true},
		"promptCapabilities":{"image":true},"sessionCapabilities":{"resume":{},"delete":{}}}}`
	new2 = `{"sessionId":"s1","availableCommands":[{"type":"command","name":"review","description":"Review"},{"type":"_other","name":"x"}],
		"configOptions":[
			{"configId":"model","name":"Model","category":"model","type":"select","currentValue":"a",
			 "options":[{"groupId":"g","name":"G","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]}]},
			{"configId":"fast","name":"Fast","type":"boolean","currentValue":true}]}`
)

// started is what Start returned.
type started struct {
	session agent.Session
	err     error
}

func (p *peers) start(o agent.StartOptions) chan started {
	o.Workspace = p.t.TempDir()
	out := make(chan started, 1)
	go func() {
		s, err := p.agent.Start(p.t.Context(), o)
		out <- started{s, err}
	}()
	return out
}

func (p *peers) result(ch chan started) (agent.Session, error) {
	p.t.Helper()
	select {
	case r := <-ch:
		if r.session != nil {
			p.t.Cleanup(func() { r.session.Close() })
		}
		return r.session, r.err
	case <-time.After(peerWait):
		p.t.Fatal("Start did not return")
	}
	return nil, nil
}

// connected is a v2 session "s1", its settings already taken.
func connected(t *testing.T) (agent.Session, *wire) {
	t.Helper()
	was := settleAfter
	settleAfter = 150 * time.Millisecond
	t.Cleanup(func() { settleAfter = was })
	p := newPeers(t, PolicyV2)
	ch := p.start(agent.StartOptions{})
	w := p.accept()
	w.answer(w.expect("initialize"), hello2)
	w.answer(w.expect("session/new"), new2)
	s, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, ok := event(t, s).(agent.SettingsReported); ok {
			return s, w
		}
	}
}

func event(t *testing.T, s agent.Session) agent.Event {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if !ok {
			t.Fatal("the session ended")
		}
		return ev
	case <-time.After(peerWait):
		t.Fatal("no event came")
	}
	return nil
}

// want checks the next events, by a short form of each.
func want(t *testing.T, s agent.Session, events ...string) {
	t.Helper()
	for _, x := range events {
		if got := short(event(t, s)); got != x {
			t.Fatalf("event %q, want %q", got, x)
		}
	}
}

// quiet checks that no event comes for a moment.
func quiet(t *testing.T, s agent.Session) {
	t.Helper()
	select {
	case ev := <-s.Events():
		t.Fatalf("unexpected event %q", short(ev))
	case <-time.After(60 * time.Millisecond):
	}
}

func short(ev agent.Event) string {
	mark := func(on bool, s string) string {
		if on {
			return s
		}
		return ""
	}
	switch e := ev.(type) {
	case agent.Delivered:
		return "delivered " + e.TurnID
	case agent.TurnStarted:
		return "started " + e.InputID
	case agent.SteerFailed:
		return "failed " + e.InputID + mark(agent.IsUndelivered(e.Err), " undelivered")
	case agent.TurnEnded:
		return "ended " + string(e.Reason) + mark(e.Interrupted, " interrupted")
	case agent.ReplyDelta:
		return "reply " + e.ReplyID + mark(e.Replace, " =") + " " + e.Text
	case agent.ThinkingDelta:
		return "thought " + e.ReplyID + mark(e.Replace, " =") + " " + e.Text
	case agent.ReplyDone:
		return "done " + e.ReplyID
	case agent.ToolStarted:
		return "tool " + e.ToolID + " " + e.Name
	case agent.ToolOutputDelta:
		return "output " + e.ToolID + " +" + e.Text
	case agent.ToolUpdated:
		s := "tool " + e.ToolID + " " + e.Name
		if e.Output != nil {
			s = "output " + e.ToolID + " " + *e.Output
		}
		return s
	case agent.ToolFinished:
		s := "finished " + e.ToolID + " " + e.Output + mark(e.IsError, " error") + mark(e.Declined, " declined")
		if e.ExitCode != nil {
			s += fmt.Sprintf(" exit %d", *e.ExitCode)
		}
		return s
	case agent.ApprovalRequested:
		return "asked " + e.ID
	case agent.ApprovalExpired:
		return "expired " + e.ID
	case agent.Failed:
		return "error " + e.Message
	}
	return fmt.Sprintf("%T", ev)
}
