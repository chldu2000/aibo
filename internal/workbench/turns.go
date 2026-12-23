package workbench

import (
	"context"
	"errors"
	"fmt"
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
}

// SendMessage sends a message, with the references drafted for the
// session, and starts the Agent's turn.
//
// A message that starts with "/word" without invoking a command is not
// sent (SlashCommandError), unless word is a command the Agent told,
// which it then invokes; with a space before it, it goes as it is.
func (w *Workbench) SendMessage(id string, o Outgoing) error {
	rest, err := w.accept(id, o)
	if err != nil || rest == nil {
		return err
	}
	return rest()
}

// SendMessageAsync is SendMessage without waiting for the native session
// to start, which can take an Agent a while: it returns once the turn
// is under way, or with why it is not, and the rest (starting the
// native session, recording the message, sending it) goes on in another
// goroutine. Only when it returns nil, done, if not nil, is called (from
// another goroutine, or before it returns) with what SendMessage would
// have returned. On an error there, nothing was recorded.
func (w *Workbench) SendMessageAsync(id string, o Outgoing, done func(error)) error {
	rest, err := w.accept(id, o)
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
// running from then on.
type outgoingTurn struct {
	id       string
	s        *session
	o        Outgoing
	text     string
	cmd      *agent.Command
	files    []agent.FileMention
	images   []agent.Image
	native   agent.Session
	info     model.Session
	ws       model.Workspace
	stopping agent.Session
}

// accept checks a message and marks its session running, so that nothing
// else starts meanwhile, and returns the rest of sending it. A message a
// control handles is handled here, and there is no rest, unless the
// control starts a turn of its own (compacting).
func (w *Workbench) accept(id string, o Outgoing) (func() error, error) {
	text, mentions := strings.TrimSpace(o.Text), o.Mentions
	images, err := w.turnImages(id, o.Attachments)
	if err != nil {
		return nil, err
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
	case s.resumeFailed != nil:
		w.mu.Unlock()
		return nil, ErrNeedsRecovery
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
		if controlled(c) {
			w.mu.Unlock()
			return w.acceptControl(id, c, text)
		}
		cmd = &c
	}
	ws, _ := w.workspace(s.info.WorkspaceID)
	files, ok := turnFiles(mentions, ws.Path, s.info.ReadDirs)
	if !ok {
		w.mu.Unlock()
		return nil, ErrNotReadable
	}
	if text == "" && cmd == nil && len(w.drafts(id)) == 0 && len(mentions) == 0 && len(images) == 0 {
		w.mu.Unlock()
		return nil, ErrEmptyMessage
	}
	if s.running {
		w.mu.Unlock()
		return nil, ErrTurnRunning
	}
	if w.ready != nil {
		if err := w.ready(s.info.Agent); err != nil {
			w.mu.Unlock()
			return nil, err
		}
	}
	if ws, _ := w.workspace(s.info.WorkspaceID); ws.Missing {
		w.mu.Unlock()
		return nil, ErrWorkspaceMissing
	}
	if err := w.load(id, s); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	// Running from here, so that nothing else starts meanwhile.
	s.running, s.err, s.items, s.needsLogin = true, nil, map[string]int{}, false
	s.since, s.retrying = w.now(), nil
	var stop agent.Session
	if w.readDirs(id, s, ws) && s.native != nil && w.dirsAtStart(s.info.Agent) {
		// The Agent reads other workspaces only from its start.
		stop = w.detach(id, s)
	}
	t := &outgoingTurn{id: id, s: s, o: o, text: text, cmd: cmd, files: files, images: images, native: s.native, info: s.info, ws: ws, stopping: stop}
	w.mu.Unlock()
	w.log.Info("turn started", "session", id, "agent", string(t.info.Agent), "references", len(w.Drafts(id)))
	return func() error { return w.deliver(t) }, nil
}

// deliver starts the accepted turn's native session if it has none,
// waiting for it, then records the message and sends it.
func (w *Workbench) deliver(t *outgoingTurn) error {
	id, s, o, text, cmd, native := t.id, t.s, t.o, t.text, t.cmd, t.native
	mentions := o.Mentions
	if t.stopping != nil {
		t.stopping.Close()
	}

	// The native session first: if it cannot be resumed, nothing is
	// recorded, and the user's words stay in the composer.
	if native == nil {
		var err error
		if native, err = w.connect(id, t.info, t.ws); err != nil {
			w.startFailed(id, err)
			return err
		}
	}

	now := w.now()
	w.mu.Lock()
	drafts := w.drafts(id)
	m := model.Message{Kind: model.UserMessage, State: model.Done, Text: text, Mentions: mentions, Attachments: o.Attachments, CreatedAt: now, FinishedAt: now}
	if cmd != nil {
		m.Command = &model.CommandCall{Name: cmd.Name, Description: cmd.Description}
	}
	seq, err := w.st.AppendMessage(id, m)
	if err != nil {
		w.finishRun(id, s)
		w.mu.Unlock()
		return err
	}
	m.Seq = seq
	if cmd != nil {
		s.commandSeq = seq
	}
	var briefs []string
	for _, r := range drafts {
		m.Refs = append(m.Refs, r.ID)
		briefs = append(briefs, r.Brief)
	}
	if len(drafts) > 0 {
		if err := w.st.Deliver(m.Refs, seq); err != nil {
			w.finishRun(id, s)
			w.mu.Unlock()
			return err
		}
		for _, r := range drafts {
			r.State, r.MessageSeq = model.Delivered, seq
		}
	}
	s.msgs = append(s.msgs, m)
	w.measure(s, len(s.msgs)-1)
	if title := commandText(cmd, text); s.info.Title == "" && !s.info.TitleManual && title != "" {
		s.info.Title = defaultTitle(title)
		w.st.SetTitle(id, s.info.Title, false)
	}
	s.info.ActiveAt, s.lastActive = now, now
	w.st.Touch(id, now)
	w.mu.Unlock()
	w.notify(Change{SessionID: id, Message: &m})

	send := text
	if cmd == nil && slashCommand.MatchString(text) {
		// Sent with a space before it: words, not a command.
		send = " " + text
	}
	if err := native.Send(context.Background(), agent.Turn{Text: refs.TurnText(briefs, send), Files: t.files, Images: t.images, Command: cmd, CollaborationMode: t.info.CollaborationMode}); err != nil {
		w.fail(id, StepSend, err)
		return err
	}
	return nil
}

// startFailed ends a turn whose native session did not start: a native
// session that cannot be resumed waits for the user to choose what to do
// (Recover).
func (w *Workbench) startFailed(id string, err error) {
	w.log.Warn("native session did not start", "session", id, "error", err.Error())
	if errors.Is(err, agent.ErrNotLoggedIn) && w.loggedOut != nil {
		// Nothing was sent: the words stay in the composer, for after
		// signing in, and there is nothing to retry.
		w.mu.Lock()
		s, ok := w.sessions[id]
		var kind agent.Kind
		if ok {
			kind = s.info.Agent
		}
		w.mu.Unlock()
		if ok {
			go w.loggedOut(kind)
		}
	}
	if !errors.Is(err, agent.ErrResumeFailed) {
		w.fail(id, StepStart, err)
		return
	}
	w.mu.Lock()
	if s, ok := w.sessions[id]; ok {
		w.finishRun(id, s)
		s.resumeFailed, s.readOnly = err, false
	}
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
}

// connect starts or resumes the session's native session and pumps its
// events.
//
// Starts do not overlap: one that finds another under way waits for it,
// and goes on in the native session it started, if it did.
func (w *Workbench) connect(id string, info model.Session, ws model.Workspace) (agent.Session, error) {
	w.mu.Lock()
	for s := w.sessions[id]; s != nil && s.starting != nil; s = w.sessions[id] {
		ch := s.starting
		w.mu.Unlock()
		<-ch
		w.mu.Lock()
	}
	s := w.sessions[id]
	if s != nil && s.native != nil {
		native := s.native
		w.mu.Unlock()
		return native, nil
	}
	if s != nil {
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
	}
	w.mu.Unlock()
	a := w.agent(info.Agent)
	if a == nil {
		return nil, fmt.Errorf("%s：%w", info.Agent, ErrUnknownAgent)
	}
	w.log.Info("native session starting", "session", id, "resume", info.NativeID(), "model", info.Model, "effort", info.Effort, "mode", info.Mode)
	mcp := &agent.MCPServer{URL: w.mcp.URL(), Token: w.mcp.Issue(id)}
	native, err := a.Start(context.Background(), agent.StartOptions{Workspace: ws.Path, Model: info.Model, Effort: info.Effort, ResumeID: info.NativeID(), MCP: mcp,
		Mode: info.Mode, Rules: info.Rules, ReadDirs: info.ReadDirs})
	if err != nil {
		w.mcp.Revoke(id)
		return nil, err
	}
	w.mu.Lock()
	if w.closing {
		w.mu.Unlock()
		native.Close()
		return nil, errWorkbenchClosing
	}
	w.sessions[id].native = native
	w.sessions[id].lastActive = w.now()
	w.pumps.Add(1)
	w.mu.Unlock()
	w.log.Info("native session started", "session", id)
	go w.pump(id, native)
	return native, nil
}

// fail ends a turn that could not start.
func (w *Workbench) fail(id string, step Step, err error) {
	w.log.Warn("turn failed to start", "session", id, "step", string(step), "error", err.Error())
	w.mu.Lock()
	if s, ok := w.sessions[id]; ok {
		w.finishRun(id, s)
		s.err = &Failure{step, err}
	}
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
}

// Stop interrupts the session's running turn.
func (w *Workbench) Stop(id string) error {
	w.mu.Lock()
	s, ok := w.sessions[id]
	if !ok {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	native := s.native
	w.mu.Unlock()
	if native == nil {
		return nil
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
	w.commandsGone(id, s)
	w.mcp.Revoke(id)
	w.log.Warn("native session ended by itself", "session", id, "running", s.running)
	changed := w.endTurn(id, s, model.Interrupted)
	s.backgroundCommands = nil
	w.mu.Unlock()
	for _, m := range changed {
		w.notify(Change{SessionID: id, Message: &m})
	}
	w.notify(Change{SessionID: id})
}
