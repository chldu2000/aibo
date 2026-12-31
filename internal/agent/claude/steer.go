package claude

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
)

// What became of the user messages written to Claude Code.
//
// Each goes with a uuid, under which Claude Code repeats it
// (--replay-user-messages, isReplay) once it takes it from its own queue:
// one sent, as its turn begins; one steered (priority "next"), at the next
// tool boundary, or, when the turn ends before, as a turn of its own begins.
// So the turn's result alone does not end the work while a steered message
// waits: the echo that follows begins the next turn.
//
// The contract tests (TestContractSteer…) check this against the installed
// Claude Code.

// InputSupport: every message is repeated once taken, except commands that
// Claude Code carries out itself. Text can join a running turn, and the
// files mentioned are text; images are left out until a contract test covers
// them.
func (s *session) InputSupport() map[agent.InputKind]agent.InputSupport {
	acked := agent.InputSupport{Acknowledged: true}
	steers := agent.InputSupport{Acknowledged: true, WhileRunning: true, Steer: true, Priority: true}
	return map[agent.InputKind]agent.InputSupport{agent.InputText: steers, agent.InputFile: steers, agent.InputImage: acked}
}

// written is a user message written to Claude Code and not repeated yet.
type written struct {
	uuid string
	id   string // agent.Turn.ID, "" when nobody asked to be told
	// steered is set when it was to join the running turn.
	steered bool
}

// errNoEcho: Claude Code went through another turn without a word of a
// message steered.
var errNoEcho = errors.New("Claude Code did not say whether it took the message")

// newUUID is a random UUID, as Claude Code names messages.
func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// writeUser writes a user message. s.mu is held. An error leaves unknown
// whether Claude Code got it.
func (s *session) writeUser(id string, content any, steer bool) error {
	m := written{uuid: newUUID(), id: id, steered: steer}
	line := map[string]any{"type": "user", "uuid": m.uuid, "message": map[string]any{"role": "user", "content": content}}
	if steer {
		line["priority"] = "next"
	}
	// Before the write: the echo waits for s.mu.
	s.parser.waiting = append(s.parser.waiting, m)
	if err := s.write(line); err != nil {
		s.parser.forget(m.uuid)
		return err
	}
	return nil
}

// Steer hands input over for the running turn.
func (s *session) Steer(_ context.Context, turn agent.Turn) error {
	content, err := turnContent(turn)
	if err != nil {
		return agent.Undelivered(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return agent.Undelivered(agent.ErrClosed)
	}
	if !s.running || s.parser.ended || s.parser.interrupting {
		return agent.Undelivered(agent.ErrNoTurnToSteer)
	}
	return s.writeUser(turn.ID, content, true)
}

// Interrupt stops the running turn, and takes back what was steered and
// waits in Claude Code's queue, which would begin another turn after it.
func (s *session) Interrupt(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.parser.interrupting {
		return nil
	}
	for _, m := range s.parser.waiting {
		if !m.steered {
			continue
		}
		s.stopNext = true
		s.nextReq++
		req := fmt.Sprintf("cancel-%d", s.nextReq)
		s.parser.cancels[req] = m.uuid
		if err := s.write(map[string]any{"type": "control_request", "request_id": req,
			"request": map[string]any{"subtype": "cancel_async_message", "message_uuid": m.uuid}}); err != nil {
			return err
		}
	}
	if s.parser.ended {
		return nil // between turns: nothing runs
	}
	return s.interrupt()
}

// interrupt asks to stop the turn running. s.mu is held.
func (s *session) interrupt() error {
	s.parser.interrupting = true
	s.nextReq++
	return s.write(map[string]any{"type": "control_request", "request_id": fmt.Sprintf("interrupt-%d", s.nextReq), "request": map[string]any{"subtype": "interrupt"}})
}

// receive turns a line of output into events, and keeps whether a turn runs:
// it does, for Send, from one turn's end until what was steered too late for
// it begins the next. s.mu is held.
func (s *session) receive(line []byte) []agent.Event {
	between := s.parser.ended
	evs := s.parser.follow(s.parser.line(line))
	for _, e := range evs {
		switch e.(type) {
		case agent.TurnEnded:
			s.running = false
		case agent.TurnStarted:
			between, s.running = false, true
			if s.stopNext {
				// The user stopped the turn it was meant for: this one too.
				if err := s.interrupt(); err != nil {
					s.log.Warn("stopping a turn that began after a stop", "error", err.Error())
				}
			}
		}
	}
	switch {
	case s.parser.ended:
		s.running = true
	case between:
		s.running = false // nothing waits any more
	}
	if !s.parser.steering() {
		s.stopNext = false
	}
	return evs
}

// forget drops a message waiting for its echo, and returns it.
func (p *parser) forget(uuid string) (written, bool) {
	i := slices.IndexFunc(p.waiting, func(m written) bool { return m.uuid == uuid })
	if i < 0 {
		return written{}, false
	}
	m := p.waiting[i]
	p.waiting = slices.Delete(p.waiting, i, i+1)
	return m, true
}

// steering reports whether a message steered waits.
func (p *parser) steering() bool {
	return slices.ContainsFunc(p.waiting, func(m written) bool { return m.steered })
}

// echo tells what the echo of a message of aibo's says. The others, as of a
// local command's output, say nothing.
func (p *parser) echo(uuid string) []agent.Event {
	m, ok := p.forget(uuid)
	checkpoint := ""
	if p.checkpoints {
		checkpoint = uuid
	}
	switch {
	case !ok || m.id == "":
		return nil
	case m.steered && p.ended:
		p.ended = false
		return []agent.Event{agent.TurnStarted{InputID: m.id, By: agent.ByEcho, Checkpoint: checkpoint}}
	}
	return []agent.Event{agent.Delivered{TurnID: m.id, By: agent.ByEcho, Checkpoint: checkpoint}}
}

// canceled reads the answer to a cancel_async_message. Claude Code says
// whether the message was still in its queue; if not, or if it does not
// know the request, the echo tells, or nothing does.
func (p *parser) canceled(request string, response json.RawMessage) []agent.Event {
	uuid, ok := p.cancels[request]
	if !ok {
		return nil
	}
	delete(p.cancels, request)
	var r struct {
		Response struct {
			Cancelled bool `json:"cancelled"`
		} `json:"response"`
	}
	if json.Unmarshal(response, &r) != nil || !r.Response.Cancelled {
		return nil
	}
	m, ok := p.forget(uuid)
	if !ok {
		return nil
	}
	p.ended = p.ended && p.steering()
	return []agent.Event{agent.SteerFailed{InputID: m.id, Err: agent.Undelivered(agent.ErrNoTurnToSteer)}}
}

// resultOver notes that a turn's result came: a message steered that still
// waits begins the next turn. If that one, too, ends without its echo,
// nothing will tell of it.
func (p *parser) resultOver() []agent.Event {
	p.waiting = slices.DeleteFunc(p.waiting, func(m written) bool { return !m.steered })
	if !p.ended {
		p.ended = len(p.waiting) > 0
		return nil
	}
	var out []agent.Event
	for _, m := range p.waiting {
		out = append(out, agent.SteerFailed{InputID: m.id, Err: errNoEcho})
	}
	p.waiting, p.ended = nil, false
	return out
}
