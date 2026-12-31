package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
)

// Steering: a message handed to the Agent to join the turn that runs.
//
// It is in the queue first, as QueuedSteering, so that nothing is lost, and
// leaves it in the transaction that records it, once the Agent confirms it:
// in the running turn, or as the message that begins the next. Until that is
// settled the session is busy: nothing else begins a turn. Whether a message
// joined cannot always be told; only the user then has it sent again.
//
// An Agent that takes messages while it works, but not into the turn, as one
// of ACP v2, has them appended instead (Appends), along the same path: when
// it takes one is its own to decide, and can be a turn's length away. One it
// took into the work at hand is recorded as of no turn, as nothing says it is
// of the one that ran.

// Errors of steering, which the shell words for the user.
var (
	// ErrCannotSteer: no turn runs that takes messages now, as while the
	// Agent starts, compacts, stops or waits for an answer.
	ErrCannotSteer = errors.New("the running turn takes no message now")
	// ErrSteerInput: the message carries what the Agent, as connected now,
	// does not take into a running turn.
	ErrSteerInput = errors.New("the Agent does not take such a message into a running turn")

	// errSteerLost: the native session is gone, or never told.
	errSteerLost = errors.New("nothing tells whether the Agent got the message")
)

// steerWait is how long after a turn ended the workbench waits to be told of
// what was steered into it, unless Options.SteerWait says.
const steerWait = 30 * time.Second

// steering reports whether a message on its way into a turn is not settled.
// w.mu is held.
func (s *session) steering() bool {
	return slices.ContainsFunc(s.queue, func(q *queued) bool { return q.State == model.QueuedSteering })
}

// busy reports whether a turn runs, or may yet begin with a message steered
// too late for the one before, or for the goal. w.mu is held.
func (s *session) busy() bool {
	return s.running || s.rolling || s.steering() || s.goal.changing || s.goal.awaited != "" || s.goal.due || s.goalGoing()
}

// takesSteering reports whether messages can join the turn cmd begins, nil
// for one of words: what an Agent's own commands do is no conversation.
func takesSteering(cmd *agent.Command) bool { return cmd == nil || !cmd.Builtin }

// CanSteer says why a message, with the references drafted for the session,
// cannot join its running turn now, nil when it can.
func (w *Workbench) CanSteer(id string, o Outgoing) error {
	support := w.InputSupport(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	if s == nil {
		return ErrNoSuchSession
	}
	var given []string
	for _, r := range w.drafts(id) {
		given = append(given, r.ID)
	}
	return w.canSteer(s, support, o, given)
}

// CanSteerQueued is CanSteer of a message of the queue.
func (w *Workbench) CanSteerQueued(id, queuedID string) error {
	support := w.InputSupport(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	if s == nil {
		return ErrNoSuchSession
	}
	for _, q := range s.queue {
		if q.ID == queuedID && !q.claimed && q.State != model.QueuedSteering {
			if w.edited(q.ID) {
				return ErrCannotSteer
			}
			return w.canSteer(s, support, Outgoing{Text: q.Text, Mentions: q.Mentions, Attachments: q.Attachments}, q.Refs)
		}
	}
	return ErrNoSuchQueued
}

// Appends reports whether what SteerMessage hands over now is appended, for
// the Agent to take in its own time, rather than steered into the turn.
func (w *Workbench) Appends(id string) bool {
	support := w.InputSupport(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[id]
	return s != nil && appends(s.native, support)
}

func steers(native agent.Session, support map[agent.InputKind]agent.InputSupport) bool {
	_, ok := native.(agent.Steerer)
	return ok && support[agent.InputText].Steer
}

func appends(native agent.Session, support map[agent.InputKind]agent.InputSupport) bool {
	_, ok := native.(agent.Appender)
	return ok && !steers(native, support) && support[agent.InputText].WhileRunning
}

// canSteer says why a message with the references given cannot join the
// running turn of an Agent declaring support, nor be appended. w.mu is held.
func (w *Workbench) canSteer(s *session, support map[agent.InputKind]agent.InputSupport, o Outgoing, given []string) error {
	takes := func(kind agent.InputKind) bool { return support[kind].Steer }
	if appends(s.native, support) {
		takes = func(kind agent.InputKind) bool { return support[kind].WhileRunning }
	} else if !steers(s.native, support) {
		return ErrSteerInput
	}
	if !s.running || s.record == nil || s.handing || s.stopped || !s.steerable || w.closing || len(w.pending(s)) > 0 {
		return ErrCannotSteer
	}
	if o.Command != "" || slashCommand.MatchString(o.Text) ||
		len(o.Mentions) > 0 && !takes(agent.InputFile) || len(o.Attachments) > 0 && !takes(agent.InputImage) {
		return ErrSteerInput
	}
	// The turn runs with the workspaces it could read as it began.
	ws, _ := w.workspace(s.info.WorkspaceID)
	var rs []model.Reference
	for _, id := range given {
		if r := w.refs[id]; r != nil {
			rs = append(rs, *r)
		}
	}
	if len(w.newDirs(s, ws, rs)) > 0 {
		return ErrSteerInput
	}
	return nil
}

// SteerMessage hands a message, with the references drafted for the
// session, to the Agent to join the running turn (CanSteer). Returning nil,
// it does not wait for the Agent: the message is in the queue until it is
// recorded.
func (w *Workbench) SteerMessage(id string, o Outgoing) error {
	return w.addQueued(id, o, true)
}

// SteerQueued has a message of the queue join the running turn. version is
// the message's as the window has it (ErrQueueChanged).
func (w *Workbench) SteerQueued(id, queuedID string, version int) error {
	support := w.InputSupport(id)
	w.mu.Lock()
	s, i, err := w.changeable(id, queuedID, version)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	q := s.queue[i]
	switch {
	case w.edited(q.ID):
		err = ErrCannotSteer
	default:
		err = w.canSteer(s, support, Outgoing{Text: q.Text, Mentions: q.Mentions, Attachments: q.Attachments}, q.Refs)
	}
	var start func()
	if err == nil {
		start, err = w.steer(id, s, q, appends(s.native, support), func(next model.Queued) error { return w.st.UpdateQueued(next, nil) })
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	w.notify(Change{SessionID: id})
	start()
	return nil
}

// QueueSteered lets a message that did not join a turn, or of which that
// cannot be told, wait for a turn of its own in its place in the queue.
func (w *Workbench) QueueSteered(id, queuedID string, version int) error {
	w.mu.Lock()
	s, i, err := w.changeable(id, queuedID, version)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	q := s.queue[i]
	next := q.Queued
	next.State, next.Version = model.QueuedWaiting, q.Version+1
	if err := w.st.UpdateQueued(next, nil); err != nil {
		w.mu.Unlock()
		return err
	}
	q.Queued, q.err, q.attempt = next, nil, ""
	s.queueRev++
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	w.advance(id)
	return nil
}

// steer marks q, checked with canSteer, as on its way, with save, and
// returns what hands it over, to be called without w.mu, which is held:
// appended, or else into the turn.
func (w *Workbench) steer(id string, s *session, q *queued, appended bool, save func(model.Queued) error) (func(), error) {
	images, err := w.turnImages(id, q.Attachments)
	if err != nil {
		return nil, err
	}
	ws, _ := w.workspace(s.info.WorkspaceID)
	files, ok := turnFiles(q.Mentions, ws.Path, s.info.ReadDirs)
	if !ok {
		return nil, ErrNotReadable
	}
	var briefs []string
	for _, rid := range q.Refs {
		r := w.refs[rid]
		if r == nil {
			return nil, ErrNoSuchReference
		}
		briefs = append(briefs, r.Brief)
	}
	next := q.Queued
	next.State, next.Version = model.QueuedSteering, q.Version+1
	if err := save(next); err != nil {
		return nil, err
	}
	q.Queued, q.err = next, nil
	q.attempt, q.target, q.appended = newID("t_"), s.record.ID, appended
	s.queueRev++

	text := strings.TrimSpace(q.Text)
	if slashCommand.MatchString(text) {
		text = " " + text // as deliver sends it
	}
	turn := agent.Turn{ID: q.attempt, Text: refs.TurnText(briefs, text), Files: files, Images: images, CollaborationMode: s.info.CollaborationMode}
	native := s.native
	var hand func(context.Context, agent.Turn) error
	if appended {
		hand = native.(agent.Appender).Append
	} else {
		hand = native.(agent.Steerer).Steer
	}
	// One after another, in the order the user gave them.
	before, done := s.lastSteer, make(chan struct{})
	s.lastSteer = done
	w.log.Info("steering", "session", id, "references", len(briefs), "appended", appended)
	return func() {
		go func() {
			defer close(done)
			if before != nil {
				<-before
			}
			if err := hand(context.Background(), turn); err != nil {
				w.mu.Lock()
				if s := w.sessions[id]; s != nil {
					w.steerFailed(id, s, turn.ID, err)
				}
				w.mu.Unlock()
				w.notify(Change{SessionID: id})
				w.advance(id)
			}
		}()
	}, nil
}

// steered returns the message of the queue handed over as attempt, or nil.
// w.mu is held.
func (s *session) steered(attempt string) *queued {
	if attempt == "" {
		return nil
	}
	i := slices.IndexFunc(s.queue, func(q *queued) bool { return q.attempt == attempt })
	if i < 0 {
		return nil
	}
	return s.queue[i]
}

// joined records a message the Agent confirmed as one of the turn it
// joined, or, appended, as of none. w.mu is held. It returns the message, or
// nil if it could not be recorded.
func (w *Workbench) joined(id string, s *session, q *queued, by agent.Evidence) *model.Message {
	m := w.steeredMessage(q, by)
	switch {
	case q.appended:
		m.Appended = true
	case s.record != nil && q.State == model.QueuedSteering:
		// Of several steered too late, the first began this turn.
		m.Steered, m.TurnID = true, s.record.ID
	default:
		m.Steered, m.TurnID = true, q.target
	}
	return w.recordSteered(id, s, q, m, func() (int, error) { return w.st.RecordSteered(id, m, q.ID) })
}

// begun begins the turn that the Agent began with a message steered too late
// for the one before. w.mu is held. It returns the message, or nil if it
// could not be recorded: the turn runs all the same.
func (w *Workbench) begun(id string, s *session, q *queued, by agent.Evidence) *model.Message {
	now := w.now()
	record := &model.Turn{ID: q.attempt, StartedAt: now}
	s.running, s.err, s.items, s.needsLogin = true, nil, s.openItems(), false
	s.since, s.retrying, s.turn = now, nil, record.ID
	s.record, s.sentSeq, s.commandSeq = nil, 0, 0
	s.halt, s.stopped, s.handing, s.stopAsked, s.steerable = NotPaused, false, false, false, true
	m := w.steeredMessage(q, by)
	m.TurnID = record.ID
	out := w.recordSteered(id, s, q, m, func() (int, error) { return w.st.BeginQueuedTurn(id, *record, m, q.ID) })
	if out != nil {
		s.record, s.sentSeq = record, out.Seq
	}
	w.log.Info("turn begun with a message steered", "session", id)
	return out
}

// steeredMessage is q as the user message the Agent confirmed. w.mu is held.
func (w *Workbench) steeredMessage(q *queued, by agent.Evidence) model.Message {
	now, c := w.now(), q.Clone()
	return model.Message{Kind: model.UserMessage, State: model.Done, Text: strings.TrimSpace(c.Text), Mentions: c.Mentions, Attachments: c.Attachments, Refs: c.Refs,
		CreatedAt: now, FinishedAt: now, Delivery: model.Accepted, DeliveryBy: by}
}

// recordSteered records m, which q becomes, with save, and takes q out of
// the queue. When that fails, the Agent has a message aibo has not: it stays,
// unknown. w.mu is held.
func (w *Workbench) recordSteered(id string, s *session, q *queued, m model.Message, save func() (int, error)) *model.Message {
	err := w.load(id, s)
	if err == nil {
		m.Seq, err = save()
	}
	if err != nil {
		s.err = &Failure{StepSave, err}
		w.holdSteered(id, s, q, model.QueuedUnknown, err)
		return nil
	}
	for _, rid := range m.Refs {
		if r := w.refs[rid]; r != nil {
			r.State, r.MessageSeq = model.Delivered, m.Seq
		}
	}
	s.msgs = append(s.msgs, m)
	w.measure(s, len(s.msgs)-1)
	s.unqueue(q)
	s.recorded = Recorded{ID: q.ID, Seq: m.Seq}
	s.info.ActiveAt, s.lastActive = m.CreatedAt, m.CreatedAt
	w.st.Touch(id, m.CreatedAt)
	w.retire(id, s)
	c := m.Clone()
	return &c
}

// steerFailed notes that a message did not join, when err is an
// agent.UndeliveredError, or that nothing tells. w.mu is held.
func (w *Workbench) steerFailed(id string, s *session, attempt string, err error) {
	q := s.steered(attempt)
	if q == nil || q.State != model.QueuedSteering {
		return
	}
	w.log.Warn("message not steered", "session", id, "undelivered", agent.IsUndelivered(err), "error", err.Error())
	if agent.IsUndelivered(err) {
		q.attempt = ""
		w.holdSteered(id, s, q, model.QueuedNotSteered, err)
	} else {
		w.holdSteered(id, s, q, model.QueuedUnknown, err)
	}
	w.retire(id, s)
}

// holdSteered keeps q in the queue as state, for err, until the user says
// what to do with it. When the Agent may have it, nothing goes on after it.
// w.mu is held.
func (w *Workbench) holdSteered(id string, s *session, q *queued, state model.QueuedState, err error) {
	q.State, q.err = state, err
	q.Version++
	s.queueRev++
	if state == model.QueuedUnknown {
		s.pause(PausedUnknown)
	}
	// Failing that, the next start finds it on its way: unknown.
	if err := w.st.UpdateQueued(q.Queued, nil); err != nil {
		w.log.Warn("saving a message not steered", "session", id, "error", err.Error())
	}
}

// loseSteers notes that nothing will tell any more what became of the
// messages on their way. w.mu is held.
func (w *Workbench) loseSteers(id string, s *session) {
	for _, q := range s.queue {
		if q.State == model.QueuedSteering {
			w.holdSteered(id, s, q, model.QueuedUnknown, errSteerLost)
		}
	}
}

// awaitSteers lets go of the native session when, a while after its turn
// ended, it has not told what became of what was steered: whether it works
// on it cannot be told, and nothing else could begin. Messages appended wait
// for as long as the Agent holds them, unless the user stopped it: it lets go
// of them then. w.mu is held.
func (w *Workbench) awaitSteers(id string, s *session, stopped bool) {
	native, turn := s.native, s.turn
	if s.running || native == nil || !s.steering() {
		return
	}
	if !stopped && !slices.ContainsFunc(s.queue, func(q *queued) bool { return q.State == model.QueuedSteering && !q.appended }) {
		return
	}
	time.AfterFunc(w.steerWait, func() {
		w.mu.Lock()
		if w.closing || w.sessions[id] != s || s.native != native || s.turn != turn || s.running || !s.steering() {
			w.mu.Unlock()
			return
		}
		w.log.Warn("steered messages not settled", "session", id)
		w.detach(id, s)
		w.mu.Unlock()
		native.Close()
		w.notify(Change{SessionID: id})
	})
}
