// Package acp drives local Agent Client Protocol executables over stdio, in
// v1 or v2 as each connection agrees (negotiate.go). The process, the
// transport and the settings are shared; what v2 does otherwise is in the
// v2 files. Each native session owns a process, including when resuming in
// the same workspace.
package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

type Agent struct {
	kind   agent.Kind
	name   string
	args   []string
	prefix string
	mu     sync.Mutex
	path   string
	pre    []string // before args: a launcher's script (ConfigureCommand)
	env    []string
	meta   map[string]any // SetClientMeta
	start  time.Duration  // SetStartTimeout; 0 is defaultStart
	log    *slog.Logger
	lists  catalog

	policy     Policy     // SetPolicy
	negotiated Negotiated // the last handshake that succeeded

	historyOf string     // SetHistoryProgram
	replays   []replayer // whose session/load reads histories; nil is replayers
}

func New(kind agent.Kind, name, command string, args []string, toolPrefix string) *Agent {
	return &Agent{kind: kind, name: name, path: command, args: slices.Clone(args), prefix: toolPrefix, log: agent.Discard}
}
func (a *Agent) Kind() agent.Kind { return a.kind }
func (a *Agent) Name() string     { return a.name }
func (a *Agent) ToolName(tool string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prefix + tool
}

func (a *Agent) SetToolPrefix(prefix string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prefix = prefix
}
func (a *Agent) SupportsReadDirs() bool              { return false }
func (a *Agent) SupportsCompaction() bool            { return false }
func (a *Agent) Configure(path string, env []string) { a.ConfigureCommand(path, nil, env) }

// ConfigureCommand points the Agent at path, which runs with pre before
// its own arguments: node.exe and the script of a launcher aibo runs past.
func (a *Agent) ConfigureCommand(path string, pre, env []string) {
	a.mu.Lock()
	moved := a.path != path || !slices.Equal(a.pre, pre)
	a.path, a.pre, a.env = path, slices.Clone(pre), slices.Clone(env)
	if moved {
		a.negotiated = Negotiated{}
		a.historyOf = "" // vouched for the command before
	}
	a.mu.Unlock()
	if moved {
		a.forget() // another program may offer other models and modes
	}
}
func (a *Agent) SetLog(log *slog.Logger) { a.mu.Lock(); defer a.mu.Unlock(); a.log = log }

// defaultStart bounds starting a session: the handshake, session/new or its
// resumption, and the settings asked for.
const defaultStart = 45 * time.Second

// SetStartTimeout bounds starting a session of this Agent, as the Cursor
// CLI's, whose session/new can take a minute on a slow network; 0 is
// the default (45 seconds).
func (a *Agent) SetStartTimeout(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.start = d
}

// SetClientMeta sets what every handshake tells the Agent in
// clientCapabilities._meta: an extension of its own, as the Cursor CLI's
// parameterizedModelPicker. Nil tells nothing.
func (a *Agent) SetClientMeta(meta map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.meta = maps.Clone(meta)
}

type capabilities struct {
	LoadSession         bool
	MCPCapabilities     struct{ HTTP bool }
	PromptCapabilities  struct{ Image bool }
	SessionCapabilities struct{ Resume, Delete, List *struct{} }
}

type sessionInfo struct {
	SessionID     string
	ConfigOptions []configOption
	Modes         *legacyModes
}

// startLimit is what SetStartTimeout set, or the default.
func (a *Agent) startLimit() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.start == 0 {
		return defaultStart
	}
	return a.start
}

func (a *Agent) Start(ctx context.Context, o agent.StartOptions) (agent.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, a.startLimit())
	defer cancel()
	s, can, err := a.connect(ctx, o.Workspace, false)
	if err != nil {
		return nil, err
	}
	s.learn = a.learn
	a.lists.mu.Lock()
	s.preferMode = a.lists.configuredDefault()
	a.lists.mu.Unlock()
	if err = s.initialize(ctx, can, o); err != nil {
		s.Close()
		return nil, err
	}
	s.awaitCommands()
	return s, nil
}

// launch starts the Agent's process in dir, for a session to talk to.
func (a *Agent) launch(dir string) (*session, error) {
	a.mu.Lock()
	path, args, env, log, meta := a.path, append(slices.Clone(a.pre), a.args...), a.env, a.log, a.meta
	historyOf := a.historyOf
	a.mu.Unlock()
	if path == "" {
		return nil, agent.ErrNotFound
	}
	// The caller's Start deadline applies to negotiation. The session owns
	// the process after Start returns.
	cmd := exec.CommandContext(context.Background(), path, args...)
	agent.BoundProcess(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	s, err := launch(a.kind, cmd, log)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agent.ErrStartFailed, err)
	}
	s.clientMeta = meta
	s.releaseDir = filepath.Base(filepath.Dir(path))
	s.historyOf = historyOf
	return s, nil
}

// initialize begins the session, or resumes it, on a connection that shook
// hands, and sets what o asks for.
func (s *session) initialize(ctx context.Context, can offers, o agent.StartOptions) error {
	s.image = can.image
	servers := []object{}
	if o.MCP != nil {
		if !can.httpMCP {
			return fmt.Errorf("%w: agent does not support HTTP MCP", agent.ErrStartFailed)
		}
		servers = append(servers, object{"type": "http", "name": "aibo", "url": o.MCP.URL, "headers": []object{{"name": "Authorization", "value": "Bearer " + o.MCP.Token}}})
	}
	method, failure := "session/new", agent.ErrStartFailed
	params := object{"cwd": o.Workspace, "mcpServers": servers}
	if o.ResumeID != "" {
		failure = agent.ErrResumeFailed
		params["sessionId"] = o.ResumeID
		switch {
		case can.resume:
			method = "session/resume"
		case can.load:
			method = "session/load"
		default:
			return fmt.Errorf("%w: ACP agent cannot resume or load sessions", failure)
		}
	}
	if s.v2 != nil && o.ResumeID != "" {
		// The Agent tells the state the session is in before it answers.
		s.v2.mu.Lock()
		s.open(o.ResumeID)
		s.v2.mu.Unlock()
	}
	err := s.call(ctx, method, params, func(raw json.RawMessage) error {
		var info sessionInfo
		if err := json.Unmarshal(raw, &info); err != nil {
			return err
		}
		id := o.ResumeID
		if id == "" {
			id = info.SessionID
		}
		if id == "" {
			return errors.New("ACP agent returned an empty sessionId")
		}
		if s.v2 != nil {
			s.emit(agent.NativeSessionStarted{ID: id})
			if o.ResumeID == "" {
				s.open(id)
			}
			// What the answer lists is all there is, whatever was told before.
			s.tellCommands(raw)
			s.configure(s.settings(info.ConfigOptions), nil, o.ResumeID == "")
			return nil
		}
		s.id = id
		s.emit(agent.NativeSessionStarted{ID: id})
		if s.early != nil && s.earlyID == id {
			s.tellCommands(s.early)
		}
		s.early = nil
		s.configure(info.ConfigOptions, info.Modes, o.ResumeID == "")
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %s: %w", failure, method, err)
	}
	// Report once the session has its settings: a mode reported before
	// would read as the Agent changing its mode itself.
	if err = s.setModel(ctx, o.Model, o.Effort); err == nil {
		err = s.setMode(ctx, o.Mode)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrStartFailed, err)
	}
	s.report()
	return nil
}

func (s *session) Events() <-chan agent.Event { return s.events }

// SupportsImages is what the handshake said (promptCapabilities.image).
func (s *session) SupportsImages() bool { return s.image }

func (s *session) Send(ctx context.Context, t agent.Turn) error {
	blocks, err := s.blocks(t)
	if err != nil {
		return err
	}
	if s.v2 != nil {
		return s.promptV2(ctx, t.ID, blocks, false)
	}
	return s.prompt(ctx, blocks)
}

// blocks are t as a prompt's content.
func (s *session) blocks(t agent.Turn) ([]object, error) {
	blocks := make([]object, 0, len(t.Images)+1)
	if len(t.Images) > 0 && !s.image {
		return nil, agent.Undelivered(agent.ErrImagesUnsupported)
	}
	for _, im := range t.Images {
		data, err := os.ReadFile(im.Path)
		if err != nil {
			return nil, agent.Undelivered(err)
		}
		blocks = append(blocks, object{"type": "image", "mimeType": im.MIME, "data": base64.StdEncoding.EncodeToString(data)})
	}
	var msg strings.Builder
	msg.WriteString(commandText(t))
	for _, f := range t.Files {
		msg.WriteString("\n")
		msg.WriteString(f.Name())
	}
	text := object{"type": "text", "text": msg.String()}
	if t.Command != nil {
		// The command starts the prompt, for the Agent to know it.
		blocks = append([]object{text}, blocks...)
	} else {
		blocks = append(blocks, text)
	}
	return blocks, nil
}
func (s *session) Compact(context.Context) error {
	return agent.Undelivered(errors.New("ACP does not expose a compaction operation"))
}
