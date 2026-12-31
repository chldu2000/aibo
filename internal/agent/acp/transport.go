package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

type object map[string]any
type envelope struct {
	ID             json.RawMessage
	Method         string
	Params, Result json.RawMessage
	Error          *rpcError
}

// rpcError is a JSON-RPC error, as the peer gave it.
type rpcError struct {
	Code    int
	Message string
	Data    json.RawMessage
}

func (e *rpcError) Error() string { return fmt.Sprintf("ACP %d: %s", e.Code, e.Message) }

// The JSON-RPC and ACP error codes aibo tells apart.
const (
	codeAuthRequired       = -32000
	codeNotFound           = -32002
	codeUnsupportedVersion = -32022
	codeInvalidParams      = -32602
	codeNoMethod           = -32601
	codeCancelled          = -32800
)

type request struct {
	receive func(json.RawMessage) error
	result  chan error
}
type session struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout         io.ReadCloser
	log            *slog.Logger
	events         chan agent.Event
	stopping, done chan struct{}
	// sending is held, shared, by whoever sends to events, and alone to set
	// ended and close them: timers and callers send too, not only the reader.
	sending sync.RWMutex
	ended   bool
	// commands notes that the Agent told its commands; early is an
	// available_commands_update that came before the session had its ID,
	// and earlyID the session it is of.
	commands  commandsTold
	early     json.RawMessage
	earlyID   string
	closeOnce sync.Once
	writeLock chan struct{}
	control   sync.Mutex // serialize outgoing turns, answers and cancellation

	// clientMeta is what the handshake tells the Agent in
	// clientCapabilities._meta (Agent.SetClientMeta).
	clientMeta map[string]any
	// releaseDir is the name of the directory the Agent's executable is in,
	// which for some tells its version (programOf).
	releaseDir string
	// historyOf is what Agent.SetHistoryProgram said of the very command
	// this process runs.
	historyOf string
	// reading is set, under mu, on a connection that reads a history
	// (history.go), which then takes all the Agent sends but its answers.
	reading *reading

	// v2 is what an ACP v2 connection keeps (v2.go), nil on a v1 one. It is
	// set once the handshake is over, before the session begins, and a
	// connection never changes its version.
	v2 *lifecycle

	// The reader sets id during the handshake, before Start returns.
	id                        string
	image                     bool
	mu                        sync.Mutex
	next, active              int
	cancelling                bool
	closing                   bool
	requests                  map[int]request
	pending                   map[string]permission
	forms                     map[string]elicitation
	options                   []configOption
	modes                     *legacyModes
	defaultModel, defaultMode string
	// preferMode is the configuration's default mode (ModeTag), which an
	// empty mode asks for in place of the Agent's own when it offers it.
	preferMode string
	// learn passes the settings a session sees to its Agent (Agent.learn).
	learn func(opts []configOption, modes *legacyModes, fresh bool)

	// Only the reader handles streamed messages and tool state.
	reply string
	// unnamed is set while reply is one aibo named, the Agent giving its
	// chunks no messageId; segment counts the tool calls and plans that
	// end such a reply, the text after them being another.
	unnamed  bool
	segment  int
	tools    map[string]bool
	declined map[string]bool
}

func launch(kind agent.Kind, cmd *exec.Cmd, log *slog.Logger) (*session, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	// Third-party stderr can include complete requests or credentials.
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	agent.ProcessStarted(kind, cmd)
	s := &session{
		cmd: cmd, stdin: in, stdout: out, log: log.With("pid", cmd.Process.Pid),
		// Until Start returns nobody reads them, and a v2 session resumed
		// while it works can tell a lot by then.
		events: make(chan agent.Event, 1024), stopping: make(chan struct{}), done: make(chan struct{}), commands: commandsTold{ch: make(chan struct{})},
		writeLock: make(chan struct{}, 1), requests: map[int]request{},
		pending: map[string]permission{}, tools: map[string]bool{}, declined: map[string]bool{},
	}
	s.log.Info("ACP process started")
	go s.read()
	return s, nil
}

// emit sends ev, waiting for room until Close. One that comes after the
// events ended is dropped: nobody follows the session any more.
func (s *session) emit(ev agent.Event) {
	s.sending.RLock()
	defer s.sending.RUnlock()
	if s.ended {
		return
	}
	select {
	case s.events <- ev:
	case <-s.stopping:
	}
}

// endEvents closes events once those sending have sent, or given up at Close.
func (s *session) endEvents() {
	s.sending.Lock()
	defer s.sending.Unlock()
	s.ended = true
	close(s.events)
}

func (s *session) Close() error {
	s.closeOnce.Do(func() {
		s.control.Lock()
		s.mu.Lock()
		s.closing = true
		forms, v2 := s.forms, s.v2
		s.forms = nil
		s.mu.Unlock()
		if v2 != nil {
			s.closeV2(v2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		s.cancelForms(ctx, forms)
		cancel()
		close(s.stopping)
		s.control.Unlock()
		timer := time.AfterFunc(time.Second, func() {
			s.cmd.Cancel()
			s.stdout.Close()
		})
		defer timer.Stop()
		s.stdin.Close()
		<-s.done
	})
	return nil
}

// Bound a blocked pipe even when a caller supplied no deadline. Killing the
// private process on a partial write keeps a later request off a broken stream.
func (s *session) write(ctx context.Context, msg object) error {
	return s.writeAfter(ctx, msg, nil)
}

// writeAfter is write, calling sending, if any, once it is msg's turn, right
// before it is written. Sending may cancel ctx: msg is then not written.
func (s *session) writeAfter(ctx context.Context, msg object, sending func()) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case <-s.done:
		return agent.Undelivered(agent.ErrClosed)
	case <-s.stopping:
		return agent.Undelivered(agent.ErrClosed)
	case <-ctx.Done():
		return agent.Undelivered(ctx.Err())
	case s.writeLock <- struct{}{}:
	}
	defer func() { <-s.writeLock }()
	if sending != nil {
		sending()
	}
	if err := ctx.Err(); err != nil {
		return agent.Undelivered(err)
	}
	stop := context.AfterFunc(ctx, func() { s.cmd.Cancel() })
	defer stop()
	msg["jsonrpc"] = "2.0"
	return json.NewEncoder(s.stdin).Encode(msg)
}

// call sends a request and waits for its answer: until ctx is done, or for
// 45 seconds when ctx has no deadline of its own (Start's, a probe's).
func (s *session) call(ctx context.Context, method string, params object, receive func(json.RawMessage) error) error {
	return s.callAfter(ctx, method, params, nil, receive)
}

// callAfter is call, with sending called right before the request is written
// (writeAfter).
func (s *session) callAfter(ctx context.Context, method string, params object, sending func(), receive func(json.RawMessage) error) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}
	r := request{receive: receive, result: make(chan error, 1)}
	s.mu.Lock()
	s.next++
	id := s.next
	s.requests[id] = r
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.requests, id); s.mu.Unlock() }()
	if err := s.writeAfter(ctx, object{"id": id, "method": method, "params": params}, sending); err != nil {
		return err
	}
	select {
	case err := <-r.result:
		return err
	case <-s.done:
		return agent.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *session) prompt(ctx context.Context, blocks []object) error {
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	if s.active != 0 {
		s.mu.Unlock()
		return agent.ErrBusy
	}
	s.next++
	id := s.next
	s.active = id
	s.mu.Unlock()
	err := s.write(ctx, object{"id": id, "method": "session/prompt", "params": object{"sessionId": s.id, "prompt": blocks}})
	if err != nil {
		s.mu.Lock()
		if s.active == id {
			s.active = 0
		}
		s.mu.Unlock()
	}
	return err
}
func (s *session) read() {
	defer close(s.done)
	defer s.endEvents()
	sc := bufio.NewScanner(s.stdout)
	sc.Buffer(make([]byte, 65536), 32<<20)
	var err error
	for sc.Scan() {
		var m envelope
		if err = json.Unmarshal(sc.Bytes(), &m); err != nil {
			break
		}
		switch {
		case s.v2 != nil:
			s.receiveV2(m)
		case m.Method != "":
			s.incoming(m)
		default:
			s.response(m)
		}
	}
	if err == nil {
		err = sc.Err()
	}
	// EOF with an open process (or invalid output) must also release Wait.
	if err != nil {
		s.cmd.Cancel()
	}
	timer := time.AfterFunc(time.Second, func() { s.cmd.Cancel() })
	if exitErr := s.cmd.Wait(); err == nil {
		err = exitErr
	}
	timer.Stop()
	s.log.Info("ACP process ended")
	active := s.v2 != nil && s.lostV2()
	s.mu.Lock()
	// A v2 Agent can go once it is told that the session closes.
	closing := s.closing && s.v2 != nil
	s.mu.Unlock()
	select {
	case <-s.stopping:
		return
	default:
		if closing {
			return
		}
	}
	message := "ACP agent closed its output"
	if err != nil {
		message = fmt.Sprintf("%s: %s", message, err)
	}
	s.emit(agent.Failed{Message: message, Exited: true})
	s.mu.Lock()
	active = active || s.active != 0
	s.active = 0
	clear(s.pending)
	clear(s.forms)
	s.mu.Unlock()
	if active {
		// It never answered the prompt: how the turn ended is unknown.
		s.emit(agent.TurnEnded{Interrupted: true})
	}
}
func (s *session) response(m envelope) {
	id, err := strconv.Atoi(string(m.ID))
	if err != nil || id < 1 {
		return
	}
	s.mu.Lock()
	r, ok := s.requests[id]
	active := s.active
	s.mu.Unlock()
	if m.Error != nil {
		err = m.Error
	}
	if ok {
		if err == nil && r.receive != nil {
			err = r.receive(m.Result)
		}
		if m.Error != nil && m.Error.Code == codeAuthRequired {
			r.result <- fmt.Errorf("%w: %w", agent.ErrNotLoggedIn, err)
		} else {
			r.result <- err
		}
		s.mu.Lock()
		delete(s.requests, id)
		s.mu.Unlock()
		return
	}
	if id != active {
		s.log.Debug("unexpected ACP response")
		return
	}
	var end struct{ StopReason string }
	if err == nil {
		err = json.Unmarshal(m.Result, &end)
		if err == nil && end.StopReason == "" {
			err = errors.New("missing ACP stopReason")
		}
	}
	reason := endReason(end.StopReason)
	if m.Error != nil {
		reason = agent.EndFailed
	}
	interrupted := end.StopReason == "cancelled" || err != nil
	if interrupted {
		// TurnEnded marks an unfinished reply interrupted in the workbench.
		s.reply, s.unnamed = "", false
	} else {
		s.finishReply()
	}
	if err != nil {
		if m.Error != nil && m.Error.Code == codeAuthRequired {
			s.emit(agent.NotLoggedIn{})
		}
		s.emit(agent.Failed{Message: err.Error()})
	}
	clear(s.tools)
	s.mu.Lock()
	s.active = 0
	s.cancelling = false
	clear(s.pending)
	forms := s.forms
	s.forms = nil
	clear(s.declined)
	s.mu.Unlock()
	s.cancelForms(context.Background(), forms)
	s.emit(agent.TurnEnded{Interrupted: interrupted, Reason: reason, Native: end.StopReason})
}

// endReason reads the stopReason of ACP v1's session/prompt; one it does
// not list is unknown.
func endReason(stop string) agent.EndReason {
	switch stop {
	case "end_turn":
		return agent.EndCompleted
	case "cancelled":
		return agent.EndCanceled
	case "max_tokens", "max_turn_requests":
		return agent.EndLimited
	case "refusal":
		return agent.EndRefused
	}
	return agent.EndUnknown
}

func (s *session) incoming(m envelope) {
	s.mu.Lock()
	active, reading := s.active, s.reading
	s.mu.Unlock()
	if reading != nil {
		s.readFrom(reading, m)
		return
	}
	var p struct {
		SessionID string
		Update    json.RawMessage
	}
	valid := json.Unmarshal(m.Params, &p) == nil && p.SessionID == s.id && s.id != ""
	if len(m.ID) > 0 {
		if m.Method == "elicitation/create" {
			s.elicit(m)
			return
		}
		if m.Method == "session/request_permission" {
			if valid && active != 0 {
				s.permission(m)
			} else {
				s.answer(m.ID, "")
			}
			return
		}
		s.log.Debug("unsupported ACP request", "method", m.Method)
		s.refuse(m.ID, codeNoMethod, "method not supported")
		return
	}
	if m.Method != "session/update" {
		s.log.Debug("unknown ACP notification", "method", m.Method)
		return
	}
	// session/load can replay all history before its reply. The workbench
	// already owns that timeline. Other session IDs cannot affect this one.
	if valid {
		s.update(p.Update, active)
		return
	}
	// The commands an Agent tells as session/new runs, before its reply
	// names the session, are kept for it: the last list, which replaces any.
	var tag struct{ SessionUpdate string }
	if s.id == "" && p.SessionID != "" && json.Unmarshal(p.Update, &tag) == nil && tag.SessionUpdate == "available_commands_update" {
		s.early, s.earlyID = p.Update, p.SessionID
	}
}
