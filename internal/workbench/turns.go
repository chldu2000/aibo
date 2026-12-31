package workbench

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
)

// A turn: the user's message sent, the native session started or resumed
// for it, its events pumped, and stopping it.

// Send sends the user's message to the session's Agent, starting or
// resuming its native session first if none is running.
//
// The session's draft references are delivered with the message: their
// blocks precede its text in what the Agent receives, and the message
// may then have no text of its own.
func (w *Workbench) Send(id, text string) error {
	return w.SendWithFiles(id, text, nil)
}

// SendWithFiles sends a message mentioning files (SendMessage).
func (w *Workbench) SendWithFiles(id, text string, mentions []model.Mention) error {
	return w.SendMessage(id, Outgoing{Text: text, Mentions: mentions})
}

// Outgoing is a message the user sends.
type Outgoing struct {
	Text string
	// Mentions are files whose paths only go to the Agent, which reads
	// them itself (ADR 0004). Each must be in the session's workspace or
	// a source workspace it may read (ErrNotReadable).
	Mentions []model.Mention
	// Attachments are images the Agent sees (ADR 0006), from
	// AttachImage for this session (ErrAttachmentGone).
	Attachments []model.Attachment
	// Command, when set, is the name of the Agent command the message
	// invokes (ADR 0008), or one of its aliases; Text is then what follows
	// it, and may be empty.
	Command string
	// goal is set for the command sendGoal sends, which goes to the Agent
	// though a control stands for it.
	goal bool
}

// SendMessage sends a message, with the references drafted for the
// session, and starts the Agent's turn. A message that is accepted and
// then does not go is a DeliveryError; unless it was recorded, it stays in
// the session's outbox (Outbox).
//
// A message that starts with "/word" without invoking a command is not
// sent (SlashCommandError), unless word is a command the Agent told,
// which it then invokes; with a space before it, it goes as it is.
func (w *Workbench) SendMessage(id string, o Outgoing) error {
	rest, err := w.accept(id, o, "", nil)
	if err != nil || rest == nil {
		return err
	}
	return rest()
}

// SendMessageAsync is SendMessage without waiting for the native session
// to start, which can take an Agent a while: it returns once the turn
// is under way and the message in the session's outbox (Outbox), or with
// why it is not, and the rest (starting the native session, recording the
// message, sending it) goes on in another goroutine. Only when it returns
// nil, done, if not nil, is called (from another goroutine, or before it
// returns) with what SendMessage would have returned.
func (w *Workbench) SendMessageAsync(id string, o Outgoing, done func(error)) error {
	rest, err := w.accept(id, o, "", nil)
	if err != nil {
		return err
	}
	if rest == nil {
		// Handled by a control, at once.
		if done != nil {
			done(nil)
		}
		return nil
	}
	w.notify(Change{SessionID: id})
	inBackground(rest, done)
	return nil
}

// inBackground runs the rest of a turn accepted, which may wait for its
// native session to start, in another goroutine, and tells done, if not
// nil, what it returned.
func inBackground(rest func() error, done func(error)) {
	go func() {
		err := rest()
		if done != nil {
			done(err)
		}
	}()
}

// outgoingTurn is a message accepted to be sent (accept): its session is
// running from then on, as turn. What it sends is fixed; pending is the
// message in the outbox, which w.mu guards.
type outgoingTurn struct {
	id, turn          string
	s                 *session
	pending           *pendingSend
	text              string
	briefs            []string
	cmd               *agent.Command
	files             []agent.FileMention
	images            []agent.Image
	collaborationMode string
	stopping          agent.Session
}

// accept checks a message, puts it in the outbox and marks its session
// running, so that nothing else starts meanwhile, and returns the rest of
// sending it. A message a control handles is handled here, and there is no
// rest, unless the control starts a turn of its own (compacting).
//
// retry, when set, is the message of the outbox to send again, with its
// own references rather than the composer's; q, when set, likewise the
// message of the queue claimed (advance). Any other waits for the queue to
// be empty (ErrQueueWaiting), but a command, which cannot be queued: only
// one that resets the context does (ErrQueueReset).
func (w *Workbench) accept(id string, o Outgoing, retry string, q *queued) (func() error, error) {
	composed := o.clone()
	o = o.clone()
	text, mentions := strings.TrimSpace(o.Text), o.Mentions
	images, err := w.turnImages(id, o.Attachments)
	if err != nil {
		return nil, err
	}
	if q != nil && len(images) > 0 {
		if err := w.connectedTakesImages(id); err != nil {
			return nil, err
		}
	}

	w.mu.Lock()
	s, ok := w.sessions[id]
	switch {
	case !ok:
		w.mu.Unlock()
		return nil, ErrNoSuchSession
	case w.closing:
		w.mu.Unlock()
		return nil, errWorkbenchClosing
	case importedReadOnly(s.info):
		w.mu.Unlock()
		return nil, ErrImportedReadOnly
	case s.resumeFailed != nil:
		w.mu.Unlock()
		return nil, ErrNeedsRecovery
	case s.rolling:
		w.mu.Unlock()
		return nil, ErrRollingBack
	case s.info.ReadOnly && (o.Command != "" || slashCommand.MatchString(o.Text)):
		w.mu.Unlock()
		return nil, ErrReadOnlySession
	}
	p := &pendingSend{o: composed}
	switch {
	case retry != "":
		if p = s.pending(retry); p == nil {
			w.mu.Unlock()
			return nil, ErrNoSuchPending
		}
	case q != nil:
		if s.paused != NotPaused {
			// Since it was claimed, as by Stop.
			w.mu.Unlock()
			return nil, errQueueHeld
		}
		p.id, p.queued = q.ID, q
		for _, rid := range q.Refs {
			r := w.refs[rid]
			if r == nil {
				w.mu.Unlock()
				return nil, ErrNoSuchReference
			}
			p.refs = append(p.refs, *r)
		}
	case o.goal: // the composer's references are not for it
	default:
		for _, r := range w.drafts(id) {
			p.refs = append(p.refs, *r)
		}
	}
	if o.Command == "" {
		if word := slashCommand.FindStringSubmatch(o.Text); word != nil {
			// Not to be sent as words, which the model could take for a
			// command it ran.
			if !w.isCommand(s, word[1]) {
				err := w.slashError(s, word[1])
				w.mu.Unlock()
				return nil, err
			}
			o.Command, text = word[1], strings.TrimSpace(strings.TrimPrefix(text, word[0]))
		}
	}
	var cmd *agent.Command
	if o.Command != "" {
		c, err := w.invoked(s, o.Command)
		if err != nil {
			w.mu.Unlock()
			return nil, err
		}
		if retry != "" {
			// Sent again, it must still be there, if that can be told, and
			// still be the Agent's.
			if _, told := w.knownCommands(s); told && !w.isCommand(s, o.Command) || controlled(c) && !o.goal {
				err := w.slashError(s, o.Command)
				w.mu.Unlock()
				return nil, err
			}
		}
		if controlled(c) && !o.goal {
			w.mu.Unlock()
			return w.acceptControl(id, c, text)
		}
		if o.goal {
			// An Agent just started may not have told its commands yet.
			c.Handling, c.Builtin = agent.ByGoal, true
		}
		cmd = &c
	}
	ws, _ := w.workspace(s.info.WorkspaceID)
	files, ok := turnFiles(mentions, ws.Path, s.info.ReadDirs)
	if !ok {
		w.mu.Unlock()
		return nil, ErrNotReadable
	}
	if text == "" && cmd == nil && len(p.refs) == 0 && len(mentions) == 0 && len(images) == 0 {
		w.mu.Unlock()
		return nil, ErrEmptyMessage
	}
	if s.busy() {
		w.mu.Unlock()
		return nil, ErrTurnRunning
	}
	if retry == "" && q == nil && len(s.queue) > 0 {
		if cmd == nil {
			w.mu.Unlock()
			return nil, ErrQueueWaiting
		}
		if cmd.Handling == agent.ByReset {
			w.mu.Unlock()
			return nil, ErrQueueReset
		}
	}
	if w.ready != nil {
		if err := w.ready(s.info.Agent); err != nil {
			w.mu.Unlock()
			return nil, err
		}
	}
	if ws.Missing {
		w.mu.Unlock()
		return nil, ErrWorkspaceMissing
	}
	if err := w.load(id, s); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	// Running from here, so that nothing else starts meanwhile.
	s.running, s.err, s.items, s.needsLogin = true, nil, s.openItems(), false
	s.since, s.retrying, s.sentSeq = w.now(), nil, 0
	s.turn, s.handing, s.stopAsked = newID("t_"), false, false
	s.halt, s.stopped, s.steerable = NotPaused, false, takesSteering(cmd)
	t := &outgoingTurn{id: id, turn: s.turn, s: s, text: text, cmd: cmd, files: files, images: images, collaborationMode: s.info.CollaborationMode}
	if w.readDirs(id, s, ws, p.refs) && s.native != nil && w.dirsAtStart(s.info.Agent) {
		// The Agent reads other workspaces only from its start.
		t.stopping = w.detach(id, s)
	}
	s.connecting = NotConnecting
	if s.native == nil {
		s.connecting = Starting
		if s.info.NativeID() != "" {
			s.connecting = Resuming
		}
	}
	m := model.Message{Kind: model.UserMessage, State: model.Done, Text: text, Mentions: mentions, Attachments: o.Attachments}
	if cmd != nil {
		m.Command = &model.CommandCall{Name: cmd.Name, Description: cmd.Description}
	}
	for _, r := range p.refs {
		m.Refs = append(m.Refs, r.ID)
		t.briefs = append(t.briefs, r.Brief)
	}
	t.pending = s.enqueue(p, t.turn, m)
	kind := s.info.Agent
	w.mu.Unlock()
	w.log.Info("turn started", "session", id, "agent", string(kind), "references", len(t.briefs))
	return func() error { return w.deliver(t) }, nil
}

// deliver starts the accepted turn's native session if it has none,
// waiting for it, then records the message and sends it.
func (w *Workbench) deliver(t *outgoingTurn) error {
	if t.stopping != nil {
		t.stopping.Close()
	}
	// The native session first: if it cannot be resumed, nothing is
	// recorded, and the message stays in the outbox.
	native, err := w.connect(t.id, func() error { return w.settled(t) })
	if err != nil {
		w.fail(t.id, t.turn, StepStart, err)
		return &DeliveryError{ID: t.pending.id, Err: err}
	}
	if t.pending.queued != nil && len(t.images) > 0 {
		// Of an Agent just started it is known only now. Not recorded yet, the
		// message goes back to the queue, where it can be edited.
		if err := takesImages(native); err != nil {
			w.fail(t.id, t.turn, StepSend, agent.Undelivered(err))
			return &DeliveryError{ID: t.pending.id, Err: err}
		}
	}
	m, err := w.commit(t)
	if err != nil {
		w.fail(t.id, t.turn, StepSave, err)
		return &DeliveryError{ID: t.pending.id, Err: err}
	}
	w.notify(Change{SessionID: t.id, Message: &m})

	send := t.text
	if t.cmd == nil && slashCommand.MatchString(send) {
		// Sent with a space before it: words, not a command.
		send = " " + send
	}
	if err := native.Send(context.Background(), agent.Turn{ID: t.turn, Text: refs.TurnText(t.briefs, send), Files: t.files, Images: t.images, Command: t.cmd, CollaborationMode: t.collaborationMode}); err != nil {
		// The Agent may have got it: it is not sent again by itself.
		w.fail(t.id, t.turn, StepSend, err)
		return &DeliveryError{ID: t.pending.id, Seq: m.Seq, Err: err}
	}
	w.handover(t.id, t.turn, m.Seq, model.Submitted)
	w.handed(t.id, t.turn, native)
	return nil
}

// connect returns the session's native session, starting or resuming it,
// and pumping its events, if it has none. wanted, when not nil, is asked,
// with w.mu held, whether it still is before one is started: its error is
// connect's. An imported session's native one is compared with it first, and
// not resumed when the user has to decide (HistoryHeldError).
//
// Starts do not overlap: one that finds another under way waits for it,
// and goes on in the native session it started, if it did.
func (w *Workbench) connect(id string, wanted func() error) (agent.Session, error) {
	w.mu.Lock()
	s := w.sessions[id]
	for s != nil && s.starting != nil {
		ch := s.starting
		w.mu.Unlock()
		<-ch
		w.mu.Lock()
		s = w.sessions[id]
	}
	if s == nil {
		w.mu.Unlock()
		return nil, ErrNoSuchSession
	}
	if wanted != nil {
		if err := wanted(); err != nil {
			w.mu.Unlock()
			return nil, err
		}
	}
	if s.native != nil {
		native := s.native
		w.mu.Unlock()
		return native, nil
	}
	started := make(chan struct{})
	s.starting = started
	defer func() {
		w.mu.Lock()
		if s.starting == started {
			s.starting = nil
		}
		w.mu.Unlock()
		close(started)
	}()
	if s.info.Import != nil && s.info.NativeID() != "" {
		w.mu.Unlock()
		err := w.checkBeforeResume(id)
		w.mu.Lock()
		switch {
		case w.closing:
			err = errWorkbenchClosing
		case w.sessions[id] != s:
			err = ErrNoSuchSession
		case err == nil && wanted != nil:
			err = wanted() // reading may have taken long
		}
		if err != nil {
			w.mu.Unlock()
			return nil, err
		}
	}
	for {
		// w.mu is held: what the session is to run on now.
		info := s.info
		info.Rules, info.ReadDirs = slices.Clone(info.Rules), slices.Clone(info.ReadDirs)
		ws, _ := w.workspace(info.WorkspaceID)
		w.mu.Unlock()
		a := w.agent(info.Agent)
		native, err := w.startNative(id, info, ws, a)
		if err != nil {
			return nil, err
		}
		does := declarations(native)
		w.mu.Lock()
		switch {
		case w.closing:
			err = errWorkbenchClosing
		case w.sessions[id] != s:
			err = ErrNoSuchSession // deleted meanwhile
		case w.outdated(s, info, ws, a):
			// A turn canceled while it started left the session free to
			// change: start again as it is now.
			w.mu.Unlock()
			w.mcp.Revoke(id)
			native.Close()
			w.mu.Lock()
			if w.sessions[id] == s && !w.closing {
				continue
			}
			w.mu.Unlock()
			return nil, ErrNoSuchSession
		}
		if err != nil {
			w.mu.Unlock()
			w.mcp.Revoke(id)
			native.Close()
			return nil, err
		}
		s.connected(native, does)
		s.accepted = historyAccepted{}
		s.lastActive = w.now()
		w.pumps.Add(1)
		w.mu.Unlock()
		w.log.Info("native session started", "session", id)
		go w.pump(id, native)
		return native, nil
	}
}

// startNative starts a native session of a on info in ws, with a new token,
// which is revoked again if it fails.
func (w *Workbench) startNative(id string, info model.Session, ws model.Workspace, a agent.Agent) (agent.Session, error) {
	if a == nil {
		return nil, fmt.Errorf("%s：%w", info.Agent, ErrUnknownAgent)
	}
	if err := startable(info, a); err != nil {
		return nil, err
	}
	w.log.Info("native session starting", "session", id, "resume", info.NativeID(), "fork", info.ForkPoint() != nil, "read_only", info.ReadOnly, "model", info.Model, "effort", info.Effort, "mode", info.Mode)
	mcp := &agent.MCPServer{URL: w.mcp.URL(), Token: w.mcp.Issue(id)}
	native, err := a.Start(context.Background(), agent.StartOptions{Workspace: ws.Path, Model: info.Model, Effort: info.Effort, ResumeID: info.NativeID(), MCP: mcp,
		Mode: info.Mode, Rules: info.Rules, ReadDirs: info.ReadDirs, Fork: info.ForkPoint(), ReadOnly: info.ReadOnly})
	if err != nil {
		w.mcp.Revoke(id)
		return nil, err
	}
	return native, nil
}

// outdated reports whether a native session started on info, in ws, by a
// is not what the session should run on by now, unless it is to start
// again after the turn anyway. w.mu is held.
func (w *Workbench) outdated(s *session, info model.Session, ws model.Workspace, a agent.Agent) bool {
	if s.restart {
		return false
	}
	now := s.info
	at, _ := w.workspace(now.WorkspaceID)
	return now.Model != info.Model || now.Effort != info.Effort || now.Mode != info.Mode || now.ReadOnly != info.ReadOnly || at.Path != ws.Path ||
		len(now.Rules) != len(info.Rules) || len(now.Rules) > 0 && !reflect.DeepEqual(now.Rules, info.Rules) ||
		w.dirsAtStart(info.Agent) && !slices.Equal(now.ReadDirs, info.ReadDirs) || w.agent(info.Agent) != a
}

// fail ends a turn that could not start, with why, unless the turn was
// canceled, or another began since. A message not recorded yet stays in
// the outbox. A native session that cannot be resumed waits for the user
// to choose what to do (Recover).
func (w *Workbench) fail(id, turn string, step Step, err error) {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || s.turn != turn {
		w.mu.Unlock()
		w.log.Info("turn given up before", "session", id, "step", string(step), "error", err.Error())
		return
	}
	why := PausedFailed
	if p := s.sending(); p != nil && p.attempt == turn {
		p.attempt, p.state, p.err = "", PendingFailed, err
		if p.queued != nil {
			s.giveBack(p)
			why = PausedItem
		}
	}
	reason := agent.EndFailed
	var changed *model.Message
	if step == StepSend || step == StepCompact {
		var state model.DeliveryState
		state, reason = failedDelivery(err)
		if reason == agent.EndUnknown {
			why = PausedUnknown
		}
		changed = w.delivery(id, s, s.sentSeq, state, "")
	}
	if m := w.endRecord(id, s, agent.TurnEnded{Reason: reason}); m != nil {
		changed = m
	}
	w.finishRun(id, s)
	s.handing, s.stopAsked = false, false
	s.halted(why)
	if step == StepStart && errors.Is(err, agent.ErrResumeFailed) {
		s.resumeFailed, s.readOnly = err, false
	} else {
		s.err = &Failure{step, err}
	}
	kind := s.info.Agent
	w.mu.Unlock()
	w.log.Warn("turn failed to start", "session", id, "step", string(step), "error", err.Error())
	if step == StepStart && errors.Is(err, agent.ErrNotLoggedIn) && w.loggedOut != nil {
		go w.loggedOut(kind)
	}
	if changed != nil {
		w.notify(Change{SessionID: id, Message: changed})
	}
	w.notify(Change{SessionID: id})
}

// Stop pauses the session's queue and its goal, then interrupts its running
// turn, also when the Agent did not pause the goal (GoalState.Err). A
// message not recorded yet, as while the Agent starts, is canceled at once
// and stays in the outbox, or the queue it came from; the start goes on,
// for whoever needs it next.
func (w *Workbench) Stop(id string) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	s.pause(PausedStopped)
	s.stopped = s.running
	// One set going, but not told yet, goes on as well.
	going := s.goalGoing() || s.goal.awaited == agent.GoalActive
	if s.goal.held = false; going || s.goal.changing || s.goal.due {
		s.goal.stopped = true
		if !s.running {
			s.halt = PausedStopped
		}
	}
	if p := s.sending(); p != nil {
		p.attempt, p.state, p.err = "", PendingCanceled, nil
		if p.queued != nil {
			s.giveBack(p)
		}
		s.turn, s.halt = "", PausedStopped
		w.finishRun(id, s)
		w.mu.Unlock()
		w.log.Info("message canceled before it was sent", "session", id)
		w.notify(Change{SessionID: id})
		return nil
	}
	s.stopAsked = s.handing
	// Between turns, what the Agent holds is all there is to stop.
	w.awaitSteers(id, s, true)
	native := s.native
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	if native == nil {
		return nil
	}
	if going {
		w.stopGoal(id, s, native)
	}
	return native.Interrupt(context.Background())
}

// pump records a native session's events until it ends.
func (w *Workbench) pump(id string, native agent.Session) {
	defer w.pumps.Done()
	for ev := range native.Events() {
		w.handle(id, native, ev)
	}
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || s.native != native {
		// Deleted, or let go (detach): another native session may be
		// running a turn of its own now.
		w.mu.Unlock()
		return
	}
	s.native = nil
	w.goalAdrift(id, s)
	w.loseSteers(id, s)
	w.commandsGone(id, s)
	w.mcp.Revoke(id)
	w.log.Warn("native session ended by itself", "session", id, "running", s.running)
	var changed []model.Message
	if s.sending() == nil {
		// Else the turn has not reached it, and starts another.
		reason := agent.EndUnknown
		if w.closing {
			reason = agent.EndCanceled
		}
		changed = w.endTurn(id, s, agent.TurnEnded{Interrupted: true, Reason: reason})
	}
	s.backgroundCommands = nil
	w.mu.Unlock()
	for _, m := range changed {
		w.notify(Change{SessionID: id, Message: &m})
	}
	w.notify(Change{SessionID: id})
}
