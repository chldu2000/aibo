package acp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// ACP v2's prompt lifecycle. session/prompt is answered once its message is
// in the conversation, not when the work is done: the end is the next idle
// state_update, and a prompt can be held, unanswered, until work that runs
// ends. Response, echo, output and states come in any order, so neither the
// response nor an idle alone ends a turn of aibo's.
//
// The Agent's work is counted in epochs: every change from active to idle
// ends one. A prompt is placed in the epoch its message went into, from the
// protocol's guarantees: a message is never told before it is inserted, and
// all a work has to tell comes before its idle. A turn ends when the epoch
// its prompt is in has. Where the evidence does not tell, the end is unknown,
// which keeps the queue from going on.

// settleAfter is how long a prompt answered after the work it was sent in
// waits for its echo to tell which work it went into, output for the turn it
// is of, and a stop for the Agent to begin what it may.
var settleAfter = 2 * time.Second

const (
	// maxHeld bounds the events held for a turn that may begin.
	maxHeld = 256
	// noEpoch is where a prompt is before it is placed.
	noEpoch = -1
)

// lifecycle is the state of an ACP v2 session. mu is held by the reader for
// each message, and by timers; it is taken after session.control and before
// session.mu.
type lifecycle struct {
	mu     sync.Mutex
	settle time.Duration
	// opened is set once the session's ID is known.
	opened atomic.Bool

	active bool
	// blind is set when the Agent could not tell its state in this epoch.
	blind      bool
	cancelling bool
	stops      int // counts the stops asked for
	epoch      int
	ends       map[int]workEnd
	// placed are the epochs of the user messages told while prompts wait.
	placed map[string]int

	// turn is the prompt that began the turn that runs, and last the epoch of
	// the last one that ended.
	turn    *prompt
	last    int
	prompts map[int]*prompt // not answered, or not placed
	appends []*prompt       // not settled, in the order sent
	lost    bool

	// early are the messages of the session that came before the answer that
	// names it.
	early []envelope
	// children are the sessions the Agent says it started from this one.
	children map[string]bool

	held   []agent.Event
	unheld bool // held for long enough: tell what comes

	messages  map[string]*message
	calls     map[string]*call
	terminals map[string]*terminal
	compacted map[string]bool
}

// prompt is a session/prompt on its way, or the one that began the turn.
type prompt struct {
	id    int    // its JSON-RPC request
	input string // agent.Turn.ID
	// floor is the first epoch its message can be in.
	floor    int
	answered bool
	message  string
	where    int
	// unsure is set when nothing tells the epoch.
	unsure bool
}

// workEnd is how an epoch ended.
type workEnd struct {
	end     agent.TurnEnded
	failure string
	login   bool
}

func newLifecycle() *lifecycle {
	return &lifecycle{settle: settleAfter, last: noEpoch, ends: map[int]workEnd{}, placed: map[string]int{}, prompts: map[int]*prompt{},
		children: map[string]bool{}, messages: map[string]*message{}, calls: map[string]*call{}, terminals: map[string]*terminal{}, compacted: map[string]bool{}}
}

// busy reports whether a turn of aibo's runs.
func (s *session) busy() bool {
	if f := s.v2; f != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.turn != nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active != 0
}

// InputSupport is what the protocol of this connection guarantees: v2
// answers a prompt once it has it, and takes one while it works. Images are
// not declared for that, which nothing verified. A key is never reused: what
// an Agent remembers after it is resumed is not certain. v1 confirms nothing,
// and has no say on a prompt sent while another runs.
func (s *session) InputSupport() map[agent.InputKind]agent.InputSupport {
	if s.v2 == nil {
		return nil
	}
	running := agent.InputSupport{WhileRunning: true, Acknowledged: true}
	out := map[agent.InputKind]agent.InputSupport{agent.InputText: running, agent.InputFile: running, agent.InputCommand: {Acknowledged: true}}
	if s.image {
		out[agent.InputImage] = agent.InputSupport{Acknowledged: true}
	}
	return out
}

// Append hands t over while a turn runs, for the Agent to take in its own
// time (agent.Appender).
func (s *session) Append(ctx context.Context, t agent.Turn) error {
	if s.v2 == nil {
		return agent.Undelivered(agent.ErrNoTurnToSteer)
	}
	blocks, err := s.blocks(t)
	if err != nil {
		return err
	}
	return s.promptV2(ctx, t.ID, blocks, true)
}

// promptV2 sends a prompt: to begin a turn, or appended to the one that runs.
// It waits only for the request to be written, as its answer can take as long
// as the work before it.
func (s *session) promptV2(ctx context.Context, input string, blocks []object, appended bool) error {
	s.control.Lock()
	defer s.control.Unlock()
	f := s.v2
	f.mu.Lock()
	switch {
	case f.lost:
		f.mu.Unlock()
		return agent.Undelivered(agent.ErrClosed)
	case !appended && f.turn != nil:
		f.mu.Unlock()
		return agent.ErrBusy
	case appended && (f.turn == nil || f.cancelling):
		f.mu.Unlock()
		return agent.Undelivered(agent.ErrNoTurnToSteer)
	}
	s.mu.Lock()
	s.next++
	p := &prompt{id: s.next, input: input, floor: f.epoch, where: noEpoch}
	s.mu.Unlock()
	if f.active && f.cancelling {
		p.floor++ // the work being stopped takes nothing more
	}
	f.prompts[p.id] = p
	if appended {
		f.appends = append(f.appends, p)
	} else {
		f.turn = p
	}
	f.mu.Unlock()

	err := s.write(ctx, object{"id": p.id, "method": "session/prompt",
		"params": object{"sessionId": s.id, "prompt": blocks, "idempotencyKey": newKey()}})
	if err != nil {
		f.mu.Lock()
		s.drop(p)
		f.mu.Unlock()
	}
	return err
}

// newKey is a random UUID.
func newKey() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// drop forgets a prompt that will not go in. f.mu is held, as by all below.
func (s *session) drop(p *prompt) {
	f := s.v2
	delete(f.prompts, p.id)
	f.appends = slices.DeleteFunc(f.appends, func(q *prompt) bool { return q == p })
	if f.turn == p {
		f.turn = nil
	}
	s.settle()
}

// receiveV2 takes one message of an ACP v2 connection.
func (s *session) receiveV2(m envelope) {
	f := s.v2
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case m.Method == "":
		if id, err := strconv.Atoi(string(m.ID)); err == nil && f.prompts[id] != nil {
			s.answered(f.prompts[id], m)
			return
		}
		s.response(m)
	case !f.opened.Load():
		// The session is not named yet: an Agent may tell of it, and ask,
		// before its answer to session/new.
		if len(f.early) < maxHeld {
			f.early = append(f.early, m)
		} else {
			s.log.Warn("ACP messages before the session dropped", "method", m.Method)
			if len(m.ID) > 0 {
				s.refuse(m.ID, codeInvalidParams, "unknown session")
			}
		}
	case len(m.ID) > 0:
		s.requested(m)
	case m.Method == "session/update":
		s.updateV2(m.Params)
	case m.Method == "$/cancel_request":
		s.withdrawn(m.Params)
	default:
		s.log.Debug("unknown ACP notification", "method", m.Method)
	}
}

// open names the session, and takes what was told of it before. f.mu is held.
func (s *session) open(id string) {
	f := s.v2
	s.id = id
	f.opened.Store(true)
	early := f.early
	f.early = nil
	for _, m := range early {
		switch {
		case len(m.ID) > 0:
			s.requested(m)
		case m.Method == "session/update":
			s.updateV2(m.Params)
		case m.Method == "$/cancel_request":
			s.withdrawn(m.Params)
		}
	}
}

// answered takes the response to a prompt: an error is certain that the
// message was not inserted, and a messageId that it was.
func (s *session) answered(p *prompt, m envelope) {
	f := s.v2
	if m.Error != nil {
		s.refused(p, m.Error)
		return
	}
	var r struct{ MessageID string }
	if json.Unmarshal(m.Result, &r) != nil || r.MessageID == "" {
		// It has the message, for all aibo knows, and gave nothing to follow
		// it by.
		s.log.Warn("ACP prompt answered without messageId", "shape", agent.Shape(m.Result))
		p.answered, p.unsure = true, true
		delete(f.prompts, p.id)
		s.settle()
		return
	}
	p.answered, p.message = true, r.MessageID
	if f.turn == p && p.input != "" {
		s.emit(agent.Delivered{TurnID: p.input, NativeID: r.MessageID, By: agent.ByResponse})
	}
	at, seen := f.placed[r.MessageID]
	switch {
	case seen:
		s.place(p, at)
	case f.epoch <= p.floor:
		s.place(p, p.floor)
	default:
		// Work ended between: into which the message went, its echo may tell.
		time.AfterFunc(f.settle, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if p.where != noEpoch || p.unsure || f.lost {
				return
			}
			if f.active {
				s.place(p, f.epoch)
			} else {
				p.unsure = true
				delete(f.prompts, p.id)
			}
			s.settle()
		})
	}
	s.settle()
}

// place puts an answered prompt in an epoch.
func (s *session) place(p *prompt, epoch int) {
	p.where = max(epoch, p.floor)
	delete(s.v2.prompts, p.id)
}

// echoed notes where a user message went, for the prompt it is of.
func (s *session) echoed(message string) {
	f := s.v2
	if message == "" || len(f.prompts) == 0 {
		return
	}
	if _, ok := f.placed[message]; !ok {
		f.placed[message] = f.epoch
	}
	for _, p := range f.prompts {
		if p.message == message {
			s.place(p, f.epoch)
			s.settle()
			return
		}
	}
}

// refused ends a prompt the Agent turned down, or let go of.
func (s *session) refused(p *prompt, err *rpcError) {
	f := s.v2
	canceled := err.Code == codeCancelled
	if f.turn != p {
		var why error = err
		if canceled {
			why = agent.ErrInputDropped
		} else if err.Code == codeAuthRequired {
			s.emit(agent.NotLoggedIn{})
		}
		s.emit(agent.SteerFailed{InputID: p.input, Err: agent.Undelivered(why)})
		s.drop(p)
		return
	}
	e := workEnd{end: agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled}}
	if !canceled {
		e.end.Reason, e.failure, e.login = agent.EndFailed, err.Error(), err.Code == codeAuthRequired
	}
	delete(f.prompts, p.id)
	s.endTurn(e)
	s.settle()
}

// state takes a state_update. Only a change from active to idle ends work: a
// state told twice, and the one a session is resumed with, end nothing.
func (s *session) state(raw json.RawMessage) {
	f := s.v2
	var u struct {
		State, StopReason string
		Error             *rpcError
	}
	if json.Unmarshal(raw, &u) != nil || u.State == "" {
		s.log.Debug("ACP state not understood", "shape", agent.Shape(raw))
		return
	}
	if u.State != "idle" {
		// requires_action is work that waits, and a state not known is never
		// taken for idle.
		f.active = true
		if u.State == "unknown" {
			f.blind = true
		}
		s.settle()
		return
	}
	if !f.active {
		return
	}
	e := endOf(u.StopReason, u.Error)
	if f.blind {
		// Work may have ended unseen: this end can be another's.
		e = workEnd{end: agent.TurnEnded{Native: u.StopReason}}
	}
	s.finishWork(e)
	f.active, f.blind, f.cancelling = false, false, false
	f.ends[f.epoch] = e
	f.epoch++
	s.settle()
}

// endOf reads the stopReason of an idle state; one left out, or not known,
// leaves the outcome unknown.
func endOf(stop string, err *rpcError) workEnd {
	e := workEnd{end: agent.TurnEnded{Reason: endReason(stop), Native: stop, Interrupted: stop == "cancelled" || stop == "error"}}
	if stop == "error" {
		e.end.Reason = agent.EndFailed
		e.failure = "ACP agent reported an error"
		if err != nil {
			e.failure, e.login = err.Error(), err.Code == codeAuthRequired
		}
	}
	return e
}

// settle ends the turn whose work is over, and says what became of the
// prompts appended, in the order they were sent, as an Agent takes them.
func (s *session) settle() {
	f := s.v2
	for {
		if t := f.turn; t != nil {
			switch {
			case t.unsure:
				// Work that still runs may be this turn's; its end is not known
				// to be.
				if f.active {
					return
				}
				f.last = f.epoch - 1
				s.endTurn(workEnd{})
			case t.where != noEpoch && t.where < f.epoch:
				f.last = t.where
				s.endTurn(f.ends[t.where])
			}
		}
		if len(f.appends) == 0 {
			break
		}
		p := f.appends[0]
		if !p.unsure && p.where == noEpoch || f.turn != nil && f.turn.where == noEpoch {
			break
		}
		f.appends = f.appends[1:]
		switch {
		case p.unsure:
			s.emit(agent.SteerFailed{InputID: p.input, Err: errors.New("the ACP agent did not tell where the message went")})
		case f.turn != nil || p.where <= f.last:
			s.emit(agent.Delivered{TurnID: p.input, NativeID: p.message, By: agent.ByResponse})
		default:
			// The work before it is over: this began work of its own.
			s.emit(agent.TurnStarted{InputID: p.input, By: agent.ByResponse})
			f.turn = p
			s.release()
		}
	}
	if len(f.appends) == 0 {
		s.release()
		f.unheld = false
	}
	if len(f.prompts) == 0 {
		clear(f.placed)
		if f.turn == nil && len(f.appends) == 0 {
			clear(f.ends)
		}
	}
}

// endTurn ends the turn that runs.
func (s *session) endTurn(e workEnd) {
	f := s.v2
	f.turn = nil
	if !f.active {
		f.cancelling = false
	}
	s.release()
	// The workbench lets go of what waits for the user as the turn ends.
	s.mu.Lock()
	pending, forms := s.pending, s.forms
	s.pending, s.forms = map[string]permission{}, nil
	clear(s.declined)
	s.mu.Unlock()
	for _, p := range pending {
		s.answer(p.rpcID, "")
	}
	s.cancelForms(context.Background(), forms)
	if e.login {
		s.emit(agent.NotLoggedIn{})
	}
	if e.failure != "" {
		s.emit(agent.Failed{Message: e.failure})
	}
	s.emit(e.end)
}

// tell emits an event of the timeline. Output that comes before the answer to
// an appended prompt, after the turn, is held for a moment: it may be of the
// turn that prompt begins.
func (s *session) tell(ev agent.Event) {
	f := s.v2
	if f.turn != nil || len(f.appends) == 0 || f.unheld {
		s.emit(ev)
		return
	}
	f.held = append(f.held, ev)
	switch len(f.held) {
	case 1:
		time.AfterFunc(f.settle, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.held) > 0 {
				f.unheld = true
				s.release()
			}
		})
	case maxHeld:
		f.unheld = true
		s.release()
	}
}

// release tells what was held.
func (s *session) release() {
	f := s.v2
	held := f.held
	f.held = nil
	for _, ev := range held {
		s.emit(ev)
	}
}

// interruptV2 stops the work that runs and the prompts held.
func (s *session) interruptV2(ctx context.Context) error {
	s.control.Lock()
	defer s.control.Unlock()
	f := s.v2
	f.mu.Lock()
	if f.lost || f.turn == nil && len(f.prompts) == 0 && !f.active {
		f.mu.Unlock()
		return nil
	}
	f.cancelling = true
	f.stops++
	turn, stop := f.turn, f.stops
	s.mu.Lock()
	pending, forms := s.pending, s.forms
	s.pending, s.forms = map[string]permission{}, nil
	s.mu.Unlock()
	f.mu.Unlock()
	err := s.write(ctx, object{"method": "session/cancel", "params": object{"sessionId": s.id}})
	err = errors.Join(err, s.cancelForms(ctx, forms))
	for _, p := range pending {
		err = errors.Join(err, s.answerContext(ctx, p.rpcID, ""))
	}
	// Without work to stop, no idle need follow: a prompt inserted a moment
	// ago may have begun none.
	time.AfterFunc(f.settle, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.lost || f.active || !f.cancelling || f.stops != stop {
			return
		}
		f.cancelling = false
		if f.turn == turn && turn != nil && turn.answered {
			f.last = max(f.last, turn.where)
			s.endTurn(workEnd{end: agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled}})
			s.settle()
		}
	})
	return err
}

// lostV2 ends all as the connection is gone, and reports whether a turn ran.
// What became of the prompts appended the workbench finds unknown.
func (s *session) lostV2() bool {
	f := s.v2
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lost = true
	s.release()
	ran := f.turn != nil
	f.turn, f.appends = nil, nil
	clear(f.prompts)
	return ran
}

// closeV2 tells the Agent the session is over, which stops its background
// work too, and gives it a moment to.
func (s *session) closeV2(f *lifecycle) {
	if !f.opened.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.call(ctx, "session/close", object{"sessionId": s.id}, nil); err != nil {
		s.log.Debug("ACP session not closed", "error", err)
	}
}
