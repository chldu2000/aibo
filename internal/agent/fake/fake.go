// Package fake is a scripted Agent: tests and the demo build drive the
// workbench with it instead of a real Agent. A Responder writes each
// turn's events, including ContextUsage. Native session IDs, turn endings
// and interrupts behave as they do in an adapter.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Kind is the fake Agent's kind.
const Kind agent.Kind = "fake"

// Responder writes the events of one turn through emit, and returns when
// the turn is over. opts are the session's, with the workbench MCP server
// it can call (CallTool). ctx is canceled when the turn is interrupted or
// the session closed; the fake then ends the turn as interrupted.
type Responder func(ctx context.Context, opts agent.StartOptions, turn agent.Turn, emit func(agent.Event))

// Agent is the scripted Agent.
type Agent struct {
	// RestartsForDirs makes it an agent.DirsAtStart, as Claude Code is.
	RestartsForDirs bool

	respond   Responder
	decisions chan Decision
	modes     chan string

	mu          sync.Mutex
	resumeFails string
	startFails  error
	held        chan struct{} // Starts wait for it to close (HoldStarts)
	sendFails   error
	sendsHeld   chan struct{} // Sends wait for it to close (HoldSends)
	starts      []agent.StartOptions
	modelSets   []ModelSet
	nextID      int
	// The Agent commands: commands, told without a session unless
	// fromSession; commandsErr fails telling them; commandLists counts
	// the asks; live are the sessions running, to tell changes to.
	commands     []agent.Command
	fromSession  bool
	commandsErr  error
	commandLists int
	live         []*session
	// inputs is what the sessions declare (SetInputs); ending how turns
	// end that are not interrupted (EndTurnsWith).
	inputs map[agent.InputKind]agent.InputSupport
	ending agent.TurnEnded
	// noImages makes the sessions take no images (RefuseImages).
	noImages bool
	// steers are the inputs steered; steer answers them (SteerWith).
	steers []agent.Turn
	steer  Steer
	// branches makes it fork and keep sessions read-only (Branch); ended
	// numbers the turns' boundaries.
	branches bool
	ended    int
	// revert and rewind answer going back, checkpoints counts those named
	// (rollback.go).
	revert      func(agent.RevertPoint) error
	rewind      Rewind
	checkpoints int
	goals       goals   // goal.go
	history     history // history.go
}

// Branch sets whether the fake forks its sessions at turns (agent.Forker)
// and keeps sessions read-only (agent.ReadOnlyEnforcer). Its turns that
// complete then tell their boundaries: "end-1", "end-2"...
func (a *Agent) Branch(can bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.branches = can
}

func (a *Agent) ForksAtTurns() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.branches
}

func (a *Agent) EnforcesReadOnly() bool { return a.ForksAtTurns() }

// Steer answers an input steered: its error is Session.Steer's, and emit
// writes events of the session, also once Steer returned.
type Steer func(turn agent.Turn, emit func(agent.Event)) error

// SteerWith makes fn answer every input steered. nil confirms them again
// while a turn runs, as at first. The sessions take steered input only as
// they declare (SetInputs).
func (a *Agent) SteerWith(fn Steer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steer = fn
}

// Steers returns the inputs steered so far, in order.
func (a *Agent) Steers() []agent.Turn {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agent.Turn(nil), a.steers...)
}

func (s *session) Steer(_ context.Context, turn agent.Turn) error {
	s.agent.mu.Lock()
	s.agent.steers = append(s.agent.steers, turn)
	fn := s.agent.steer
	s.agent.mu.Unlock()
	if fn != nil {
		return fn(turn, s.emit)
	}
	s.mu.Lock()
	running := s.cancel != nil
	s.mu.Unlock()
	if !running {
		return agent.Undelivered(agent.ErrNoTurnToSteer)
	}
	s.emit(agent.Delivered{TurnID: turn.ID, By: agent.ByEcho})
	return nil
}

// Append is Steer for an Agent that declares WhileRunning alone.
func (s *session) Append(ctx context.Context, turn agent.Turn) error { return s.Steer(ctx, turn) }

// emit writes an event, unless the session is closed.
func (s *session) emit(e agent.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.events <- e
	}
}

// RefuseImages sets whether the fake's sessions, running ones too, take no
// images (agent.ImageSupport).
func (a *Agent) RefuseImages(refuse bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noImages = refuse
}

func (s *session) SupportsImages() bool {
	s.agent.mu.Lock()
	defer s.agent.mu.Unlock()
	return !s.agent.noImages
}

// SetInputs sets what the fake's sessions declare for each kind of input
// (agent.InputDeclarer); none at first. With text Acknowledged, each turn
// sent is confirmed (agent.Delivered) before its other events.
func (a *Agent) SetInputs(in map[agent.InputKind]agent.InputSupport) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inputs = maps.Clone(in)
}

// EndTurnsWith makes the turns that are not interrupted end with e, rather
// than completed.
func (a *Agent) EndTurnsWith(e agent.TurnEnded) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ending = e
}

func (s *session) InputSupport() map[agent.InputKind]agent.InputSupport {
	s.agent.mu.Lock()
	defer s.agent.mu.Unlock()
	return maps.Clone(s.agent.inputs)
}

// SetCommands sets the fake's Agent commands. fromSession makes it tell
// them only from a native session, as Claude Code does: as it starts.
func (a *Agent) SetCommands(cmds []agent.Command, fromSession bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.commands, a.fromSession = append([]agent.Command(nil), cmds...), fromSession
}

// ChangeCommands changes the commands, which every running native
// session then tells (CommandsChanged), as on a skill added.
func (a *Agent) ChangeCommands(cmds []agent.Command) {
	a.mu.Lock()
	a.commands = append([]agent.Command(nil), cmds...)
	live := append([]*session(nil), a.live...)
	a.mu.Unlock()
	for _, s := range live {
		s.mu.Lock()
		if !s.closed {
			s.events <- agent.CommandsChanged{Commands: append([]agent.Command(nil), cmds...)}
		}
		s.mu.Unlock()
	}
}

// FailCommands makes telling the commands without a session fail with
// err; nil tells them again.
func (a *Agent) FailCommands(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.commandsErr = err
}

// CommandLists counts the asks for the commands without a session.
func (a *Agent) CommandLists() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.commandLists
}

// Commands tells the commands set (SetCommands), or that only a session
// tells them.
func (a *Agent) Commands(context.Context, string) ([]agent.Command, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.commandLists++
	if a.fromSession {
		return nil, agent.ErrCommandsFromSession
	}
	if a.commandsErr != nil {
		return nil, a.commandsErr
	}
	return append([]agent.Command(nil), a.commands...), nil
}

// New returns a fake Agent answering every turn with respond.
func New(respond Responder) *Agent {
	return &Agent{respond: respond, ending: agent.TurnEnded{Reason: agent.EndCompleted}, decisions: make(chan Decision, 64), modes: make(chan string, 64)}
}

// Decision is an answer to an approval request a Responder emitted.
type Decision struct {
	ID, OptionID, Note string
	Answers            map[string][]string
}

// Decisions delivers the answers to approval requests, for Responders to
// wait on.
func (a *Agent) Decisions() <-chan Decision { return a.decisions }

// ModeChanges delivers the modes set on running sessions.
func (a *Agent) ModeChanges() <-chan string { return a.modes }

// The fake's modes; ModeAsk is its default.
const (
	ModeAsk   = "ask"
	ModeEdits = "edits"
	ModeAuto  = "auto"
)

// Modes are the fake's: one of each risk.
func (a *Agent) Modes(context.Context) ([]agent.Mode, error) {
	return []agent.Mode{
		{ID: ModeAsk, Name: "Ask", Description: "问过再做", Risk: agent.Safe, Default: true},
		{ID: ModeEdits, Name: "Edits", Description: "改文件不问", Risk: agent.Caution},
		{ID: ModeAuto, Name: "Auto", Description: "什么都不问", Risk: agent.Danger},
	}, nil
}

func (a *Agent) Kind() agent.Kind { return Kind }
func (a *Agent) Name() string     { return "假 Agent" }

// ToolName is the tool's own name: the fake calls tools by it.
func (a *Agent) ToolName(tool string) string { return tool }

// FailResumes makes every Start that resumes fail with ErrResumeFailed
// and why, as an Agent that lost its native sessions; "" stops it.
func (a *Agent) FailResumes(why string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.resumeFails = why
}

// FailStarts makes every Start fail with err, as an Agent signed out does
// (agent.ErrNotLoggedIn); nil starts again.
func (a *Agent) FailStarts(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startFails = err
}

// HoldStarts makes every Start wait until release is called (or its
// context ends), as an Agent slow to start does.
func (a *Agent) HoldStarts() (release func()) {
	ch := make(chan struct{})
	a.mu.Lock()
	a.held = ch
	a.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			if a.held == ch {
				a.held = nil
			}
			a.mu.Unlock()
			close(ch)
		})
	}
}

// FailSends makes every Send fail with err, no turn begun; nil sends
// again.
func (a *Agent) FailSends(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sendFails = err
}

// HoldSends makes every Send wait until release, called once, before its
// turn begins.
func (a *Agent) HoldSends() (release func()) {
	ch := make(chan struct{})
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sendsHeld = ch
	return func() {
		a.mu.Lock()
		a.sendsHeld = nil
		a.mu.Unlock()
		close(ch)
	}
}

// DirsAtStart says whether a session given ReadDirs must start again.
func (a *Agent) DirsAtStart() bool { return a.RestartsForDirs }

// Starts returns the options of every Start so far, in order.
func (a *Agent) Starts() []agent.StartOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agent.StartOptions(nil), a.starts...)
}

func (a *Agent) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	a.mu.Lock()
	a.starts = append(a.starts, opts)
	if held := a.held; held != nil {
		a.mu.Unlock()
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		a.mu.Lock()
	}
	if err := a.startFails; err != nil {
		a.mu.Unlock()
		return nil, err
	}
	if (opts.ResumeID != "" || opts.Fork != nil) && a.resumeFails != "" {
		why := a.resumeFails
		a.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", agent.ErrResumeFailed, why)
	}
	id := opts.ResumeID
	if id == "" {
		a.nextID++
		id = fmt.Sprintf("fake-native-%d", a.nextID)
	}
	a.mu.Unlock()
	s := &session{agent: a, respond: a.respond, opts: opts, decisions: a.decisions, modes: a.modes, events: make(chan agent.Event, 256)}
	s.events <- agent.NativeSessionStarted{ID: id}
	s.events <- reported(opts.Model, opts.Effort)
	s.events <- modeOf(opts.Mode)
	s.openGoal()
	a.mu.Lock()
	if a.fromSession {
		s.events <- agent.CommandsChanged{Commands: append([]agent.Command(nil), a.commands...)}
	}
	a.live = append(a.live, s)
	a.mu.Unlock()
	return s, nil
}

// DefaultModel is the model the fake says it uses when given none.
const DefaultModel = "fake-default"

// reported is what the fake says it uses.
func reported(model, effort string) agent.SettingsReported {
	if model == "" {
		model = DefaultModel
	}
	return agent.SettingsReported{Model: model, Effort: effort}
}

// ModelSet is a SetModel on one of the fake's sessions.
type ModelSet struct{ Model, Effort string }

// ModelSets returns every SetModel so far, in order.
func (a *Agent) ModelSets() []ModelSet {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]ModelSet(nil), a.modelSets...)
}

type session struct {
	agent     *Agent
	respond   Responder
	opts      agent.StartOptions
	decisions chan Decision
	modes     chan string
	events    chan agent.Event

	mu     sync.Mutex
	cancel context.CancelFunc // of the running turn
	closed bool
	goal   *agent.Goal
	turns  sync.WaitGroup
}

func (s *session) Events() <-chan agent.Event { return s.events }

func (s *session) Send(_ context.Context, turn agent.Turn) error {
	s.agent.mu.Lock()
	err, held, acked := s.agent.sendFails, s.agent.sendsHeld, s.agent.inputs[agent.InputText].Acknowledged
	checkpoint := s.agent.checkpoint()
	s.agent.mu.Unlock()
	if held != nil {
		<-held
	}
	if err != nil {
		return err
	}
	if len(turn.Images) > 0 && !s.SupportsImages() {
		return agent.Undelivered(agent.ErrImagesUnsupported)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("fake: session closed")
	}
	if s.cancel != nil {
		return errors.New("fake: a turn is already running")
	}
	s.begin(turn, acked, checkpoint)
	return nil
}

// begin runs a turn. s.mu is held.
func (s *session) begin(turn agent.Turn, acked bool, checkpoint string) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.turns.Add(1)
	opts := s.opts
	go func() {
		defer s.turns.Done()
		if (acked || checkpoint != "") && turn.ID != "" {
			s.events <- agent.Delivered{TurnID: turn.ID, NativeID: "fake-" + turn.ID, By: agent.ByResponse, Checkpoint: checkpoint}
		}
		if turn.Text == CompactTurn {
			s.events <- agent.Compacted{Trigger: "manual", PreTokens: 1000, PostTokens: 100}
		} else {
			s.respond(ctx, opts, turn, func(e agent.Event) { s.events <- e })
		}
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
		s.agent.mu.Lock()
		end := s.agent.ending
		if s.agent.branches && end.Boundary == "" {
			s.agent.ended++
			end.Boundary = fmt.Sprintf("end-%d", s.agent.ended)
		}
		s.agent.mu.Unlock()
		if ctx.Err() != nil {
			end = agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled}
		}
		s.events <- end
		cancel()
		s.goOn()
	}()
}

func (s *session) Interrupt(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

func (s *session) RespondApproval(_ context.Context, id, optionID, note string) error {
	s.decisions <- Decision{ID: id, OptionID: optionID, Note: note}
	return nil
}

func (s *session) RespondQuestion(_ context.Context, id string, answers map[string][]string) error {
	s.decisions <- Decision{ID: id, Answers: answers}
	return nil
}

// Compact runs a turn that compacts: it reports Compacted, manual.
func (s *session) Compact(ctx context.Context) error {
	return s.Send(ctx, agent.Turn{Text: CompactTurn})
}

// CompactTurn is the text of the turns Compact runs, for Responders to
// tell them apart; the default answer reports Compacted.
const CompactTurn = "\x00compact"

// SetMode records the mode, which ModeChanges delivers, and reports it.
func (s *session) SetMode(_ context.Context, mode string) error {
	s.mu.Lock()
	s.opts.Mode = mode
	s.mu.Unlock()
	s.modes <- mode
	s.events <- modeOf(mode)
	return nil
}

// modeOf is the mode the fake says it is in: its default for none.
func modeOf(mode string) agent.ModeReported {
	if mode == "" {
		mode = ModeAsk
	}
	return agent.ModeReported{ID: mode}
}

// SetModel applies to the turns to come, which see it in their options,
// and reports it as what the fake uses.
func (s *session) SetModel(_ context.Context, model, effort string) error {
	s.agent.mu.Lock()
	fail, during := s.agent.goals.models, s.agent.goals.timing != agent.ModelBetweenTurns
	s.agent.mu.Unlock()
	if fail != nil {
		return fail
	}
	s.mu.Lock()
	if s.cancel != nil && !during {
		s.mu.Unlock()
		return errors.New("fake: a turn is running")
	}
	s.opts.Model, s.opts.Effort = model, effort
	s.mu.Unlock()
	s.agent.mu.Lock()
	s.agent.modelSets = append(s.agent.modelSets, ModelSet{model, effort})
	s.agent.mu.Unlock()
	s.events <- reported(model, effort)
	return nil
}

func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.agent.mu.Lock()
	for i, l := range s.agent.live {
		if l == s {
			s.agent.live = append(s.agent.live[:i], s.agent.live[i+1:]...)
			break
		}
	}
	s.agent.mu.Unlock()
	s.turns.Wait()
	close(s.events)
	return nil
}

// Stream emits text as reply id in chunks of a few characters, one every
// delay, then ends the reply. It stops early when ctx is canceled.
func Stream(ctx context.Context, emit func(agent.Event), id, text string, delay time.Duration) {
	for rest := text; rest != ""; {
		n := 0
		for i := 0; i < 4 && n < len(rest); i++ {
			_, size := utf8.DecodeRuneInString(rest[n:])
			n += size
		}
		emit(agent.ReplyDelta{ReplyID: id, Text: rest[:n]})
		rest = rest[n:]
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
	emit(agent.ReplyDone{ReplyID: id})
}

var refBlock = regexp.MustCompile(`<aibo-reference id="([^"]+)">`)

// Demo answers every turn with a canned Markdown reply, streamed at the
// pace of a model. Given references, it first reads them through the
// workbench MCP server, as a real Agent would. The demo build uses it
// while no real Agent is wired.
func Demo(ctx context.Context, opts agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
	text := refBlock.ReplaceAllString(turn.Text, "")
	if i := strings.LastIndex(text, "</aibo-reference>"); i >= 0 {
		text = text[i+len("</aibo-reference>"):]
	}
	var b strings.Builder
	for _, m := range refBlock.FindAllStringSubmatch(turn.Text, -1) {
		out, isErr, err := CallTool(ctx, opts.MCP, "read_reference", map[string]any{"ref_id": m[1]})
		switch {
		case err != nil:
			fmt.Fprintf(&b, "读取引用 `%s` 失败：%v\n\n", m[1], err)
		case isErr:
			fmt.Fprintf(&b, "读取引用 `%s` 时出错：%s\n\n", m[1], out)
		default:
			lines := strings.Split(strings.TrimSpace(out), "\n")
			fmt.Fprintf(&b, "我用 `read_reference` 读了引用 `%s`（%d 行），开头是：\n\n```text\n%s\n```\n\n", m[1], len(lines), strings.Join(lines[:min(len(lines), 8)], "\n"))
		}
	}
	if t := strings.TrimSpace(text); t != "" {
		b.WriteString("收到你的消息：\n\n> " + strings.ReplaceAll(t, "\n", "\n> ") + "\n\n")
	}
	b.WriteString("这是**假 Agent** 的演示回复，用来验证工作台的各层已经打通：\n\n" +
		"1. 消息写入会话存储，按序号编址；\n" +
		"2. 回复以流式 Markdown 显示，完成后改为静态渲染；\n" +
		"3. 重启 aibo 后，历史仍然在。\n")
	Stream(ctx, emit, "reply", b.String(), 25*time.Millisecond)
}

// CallTool calls a tool of the workbench MCP server, as an Agent given
// srv would, and returns its text and whether it is a tool error.
func CallTool(ctx context.Context, srv *agent.MCPServer, tool string, args map[string]any) (string, bool, error) {
	if srv == nil {
		return "", false, errors.New("没有注入工作台的 MCP server")
	}
	hc := &http.Client{Transport: bearer{token: srv.Token}}
	c := mcp.NewClient(&mcp.Implementation{Name: "aibo-fake-agent"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: hc, MaxRetries: -1}, nil)
	if err != nil {
		return "", false, err
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String(), res.IsError, nil
}

// bearer adds a session's token to its requests.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}
