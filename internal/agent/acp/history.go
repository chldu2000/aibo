package acp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Finding and reading the native sessions of an ACP v1 Agent
// (agent.HistoryProvider): session/list tells them, and session/load tells
// a conversation again before it answers. Each call has a process of its
// own, which starts no session, gets no prompt and no MCP server, changes no
// setting, and is refused whatever it asks.
//
// ACP does not promise that session/load leaves the session as it was, so it
// is used only with the programs seen to (replayers), and only when the
// registration is known to run that program (SetHistoryProgram): what a
// program says of itself proves nothing. v2 has no session/load.

var _ agent.HistoryProvider = (*Agent)(nil)

const (
	// maxRead bounds one list or reading; an Agent that says nothing is given
	// up on much sooner (startLimit).
	maxRead = 30 * time.Minute
	// historyBatch is how many items ReadHistory hands over at a time.
	historyBatch = 100
)

// program is which one answered the handshake, and its version, as far as
// it can be told.
type program struct{ name, version string }

// programOf reads the answer to initialize. The Cursor CLI does not name
// itself there: its way to log in tells it, and its version is that of the
// directory it is installed in (release), as on Windows.
func programOf(raw json.RawMessage, release string) program {
	var who struct {
		AgentInfo struct{ Name, Version string }
	}
	if json.Unmarshal(raw, &who) == nil && who.AgentInfo.Name != "" {
		return program{who.AgentInfo.Name, who.AgentInfo.Version}
	}
	var login struct{ AuthMethods []struct{ ID string } }
	if json.Unmarshal(raw, &login) == nil {
		for _, m := range login.AuthMethods {
			if m.ID == "cursor_login" {
				return program{"Cursor", release}
			}
		}
	}
	return program{}
}

// replayer is a program whose session/load was seen to leave the session,
// its place in the list and its settings as they were, asking for nothing.
type replayer struct {
	program
	// confined: it was also seen to refuse a session of another directory,
	// which stands in for a list that tells the directory.
	confined bool
}

// replayers were verified on 2026-12-31, on Windows
// (.scratch/import-agent-sessions/spec.md). Another version is not taken to
// do the same: verify it (TestContractHistoryUnchanged) and add it.
var replayers = []replayer{
	{program: program{"OpenCode", "2.4.2"}},
	{program: program{"Cursor", "2026.11.22-e9042b2"}},
}

// SetHistoryProgram says that the command configured is that of the program
// of this name ("OpenCode", "Cursor"), as whoever registered the Agent made
// sure: histories may be read if its version was verified too (replayers).
// "", the default, vouches for nothing, and session/load then reads none.
// Pointing the Agent at another command (ConfigureCommand) takes it back.
func (a *Agent) SetHistoryProgram(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.historyOf = name
}

// replayer returns what is known of the session/load of p, which is what the
// process said it is; registered is what its registration vouches for.
func (a *Agent) replayer(p program, registered string) (replayer, bool) {
	if p.name == "" || p.name != registered {
		return replayer{}, false
	}
	a.mu.Lock()
	known := a.replays
	a.mu.Unlock()
	if known == nil {
		known = replayers
	}
	i := slices.IndexFunc(known, func(r replayer) bool { return r.program == p })
	if i < 0 {
		return replayer{}, false
	}
	return known[i], true
}

// reading is a connection that lists or reads histories.
type reading struct {
	*session
	parent context.Context // the caller's
	ctx    context.Context // ends too when the reading fails (abort)
	abort  context.CancelCauseFunc
	stop   context.CancelFunc
	limit  time.Duration // how long the Agent may say nothing

	support  agent.HistorySupport
	list     bool
	confined bool

	mu sync.Mutex
	// id is the session to read, and phase how far its loading is.
	id    string
	phase loadPhase
	// idle ends a load that stalls; it is set while loading.
	idle   *time.Timer
	replay *replay
}

// loadPhase tells what an update of the session to read is.
type loadPhase int

const (
	loadUnsent   loadPhase = iota // no part of the replay: session/load was not sent
	loadSent                      // the replay
	loadAnswered                  // no part of it any more
)

// openHistory starts the Agent's process to read histories of workspace.
// The caller closes what it returns.
func (a *Agent) openHistory(ctx context.Context, workspace string) (*reading, error) {
	if !filepath.IsAbs(workspace) {
		return nil, agent.ErrHistoryWorkspace
	}
	limit := a.startLimit()
	starting, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	s, can, err := a.connect(starting, workspace, true)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	h := &reading{session: s, parent: ctx, limit: limit, replay: newReplay()}
	bounded, stop := context.WithTimeout(ctx, maxRead)
	h.stop = stop
	h.ctx, h.abort = context.WithCancelCause(bounded)
	h.support.Resume = can.resume || can.load
	if s.v2 == nil {
		known, ok := a.replayer(can.program, s.historyOf)
		h.list, h.confined = can.list, known.confined
		h.support.List = can.list
		h.support.Read = can.load && ok && (can.list || known.confined)
		h.support.ReadUnsafe = can.load && !ok
	}
	s.mu.Lock()
	s.reading = h
	s.mu.Unlock()
	return h, nil
}

// close ends the process, which is gone when it returns.
func (h *reading) close() {
	h.session.Close()
	h.abort(nil)
	h.stop()
}

// request sends one request, and words why it failed without the Agent's
// own words, which may quote the history.
func (h *reading) request(limit time.Duration, method string, params object, receive func(json.RawMessage) error) error {
	return h.requestAfter(limit, method, params, nil, receive)
}

// requestAfter is request, with sending called right before it is written.
func (h *reading) requestAfter(limit time.Duration, method string, params object, sending func(), receive func(json.RawMessage) error) error {
	ctx, cancel := context.WithTimeout(h.ctx, limit)
	defer cancel()
	err := h.callAfter(ctx, method, params, sending, receive)
	if ended := h.ended(); ended != nil {
		return ended
	}
	var rpc *rpcError
	switch {
	case err == nil, errors.Is(err, agent.ErrHistoryUnreliable):
		return err
	case errors.Is(err, agent.ErrNotLoggedIn):
		return agent.ErrNotLoggedIn
	case errors.As(err, &rpc):
		why := agent.ErrHistoryInterrupted
		switch {
		case rpc.Code == codeNoMethod:
			why = agent.ErrHistoryUnsupported
		case rpc.Code == codeNotFound, rpc.Code == codeInvalidParams && method == "session/load":
			// The Cursor CLI's answer for a session it does not have.
			why = agent.ErrHistoryNotFound
		}
		return fmt.Errorf("%w: %s: ACP error %d", why, method, rpc.Code)
	}
	return fmt.Errorf("%w: %s: %w", agent.ErrHistoryInterrupted, method, err)
}

// ended is why the reading is over before its end, if it is: the caller's
// context as it is, or what the reader found.
func (h *reading) ended() error {
	if err := h.parent.Err(); err != nil {
		return err
	}
	err := context.Cause(h.ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", agent.ErrHistoryInterrupted, err)
	}
	return err
}

// readFrom takes a request or a notification of the Agent, on the reader.
func (s *session) readFrom(h *reading, m envelope) {
	if len(m.ID) > 0 {
		// Reading a history needs nothing of aibo. Whatever this is for, it is
		// refused, and what was read is not to be trusted.
		s.log.Warn("ACP request refused while reading a history", "method", m.Method)
		// Answered first: once aborted, the connection closes.
		defer h.abort(fmt.Errorf("%w: %s", agent.ErrHistoryUnsafe, requestName(m.Method)))
		switch m.Method {
		case "session/request_permission":
			s.answer(m.ID, "")
		case "elicitation/create":
			s.answerForm(context.Background(), m.ID, agent.ElicitationResult{Action: "decline"})
		default:
			s.refuse(m.ID, codeNoMethod, "method not supported")
		}
		return
	}
	if m.Method != "session/update" {
		s.log.Debug("unknown ACP notification", "method", m.Method)
		return
	}
	var p struct {
		SessionID string
		Update    json.RawMessage
	}
	if json.Unmarshal(m.Params, &p) != nil {
		h.abort(damaged("session/update"))
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.id == "" || p.SessionID != h.id || h.phase == loadAnswered {
		// Another session's, or not of the replay: it ends with the answer.
		s.log.Debug("ACP update outside the history read")
		return
	}
	if h.phase == loadUnsent {
		// Nothing was asked of the session yet. If its conversation goes on,
		// what comes next could not be told from the replay.
		if !connectionState(p.Update) {
			s.log.Debug("ACP session goes on before it is loaded", "shape", agent.Shape(p.Update))
			h.abort(agent.ErrHistoryChanging)
		}
		return
	}
	h.idle.Reset(h.limit)
	if err := h.replay.update(p.Update); err != nil {
		s.log.Debug("ACP history not understood", "shape", agent.Shape(p.Update))
		h.abort(err)
	}
}

// requestName is a method's name for an error, only when it is one of ACP's.
func requestName(method string) string {
	for _, known := range []string{"session/", "elicitation/", "fs/", "terminal/"} {
		if strings.HasPrefix(method, known) && len(method) < 64 {
			return method
		}
	}
	return "another request"
}

// listed is a session as session/list tells it.
type listed struct{ SessionID, Cwd, Title, UpdatedAt string }

func (h *reading) page(workspace, cursor string) ([]listed, string, error) {
	params := object{"cwd": workspace}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var page struct {
		Sessions   []listed
		NextCursor string
	}
	err := h.request(h.limit, "session/list", params, func(raw json.RawMessage) error {
		if json.Unmarshal(raw, &page) != nil {
			return damaged("session/list")
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if page.NextCursor != "" && page.NextCursor == cursor {
		return nil, "", fmt.Errorf("%w: session/list repeats its cursor", agent.ErrHistoryInterrupted)
	}
	return page.Sessions, page.NextCursor, nil
}

// find looks a session up in the list of the workspace.
func (h *reading) find(workspace, id string) (listed, error) {
	seen := map[string]bool{}
	for cursor := ""; ; {
		sessions, next, err := h.page(workspace, cursor)
		if err != nil {
			return listed{}, err
		}
		for _, s := range sessions {
			if s.SessionID == id {
				return s, nil
			}
		}
		if next == "" {
			return listed{}, agent.ErrHistoryNotFound
		}
		if seen[next] {
			return listed{}, fmt.Errorf("%w: session/list repeats its pages", agent.ErrHistoryInterrupted)
		}
		seen[next], cursor = true, next
	}
}

// expect names the session to read: from now on its conversation must not go
// on by itself.
func (h *reading) expect(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.id = id
}

// load has the Agent tell the session expected again. What it tells from the
// writing of the request to the answer, as the reader sees them, is the
// history. The request may wait to be written; until then nothing is. What
// the Agent sent just before it got the request, and nothing earlier, cannot
// be told apart: ACP marks no beginning of a replay.
func (h *reading) load(workspace string) error {
	sending := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.phase = loadSent
		h.idle = time.AfterFunc(h.limit, func() {
			h.abort(fmt.Errorf("%w: the Agent stopped answering", agent.ErrHistoryInterrupted))
		})
	}
	done := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.phase = loadAnswered
		if h.idle != nil {
			h.idle.Stop()
		}
	}
	defer done()
	return h.requestAfter(maxRead, "session/load", object{"sessionId": h.id, "cwd": workspace, "mcpServers": []object{}}, sending,
		func(json.RawMessage) error {
			done() // its settings are not aibo's to use
			return nil
		})
}

// HistorySupport asks the Agent in a handshake.
func (a *Agent) HistorySupport(ctx context.Context, workspace string) (agent.HistorySupport, error) {
	h, err := a.openHistory(ctx, workspace)
	if err != nil {
		return agent.HistorySupport{}, err
	}
	defer h.close()
	return h.support, nil
}

// ListHistory lists the sessions the Agent tells to be of the workspace. It
// chooses the size of its pages; a cursor of one process goes to the next.
func (a *Agent) ListHistory(ctx context.Context, q agent.HistoryQuery) (agent.HistoryPage, error) {
	if q.Archived {
		return agent.HistoryPage{}, agent.ErrHistoryUnsupported // ACP tells of none
	}
	h, err := a.openHistory(ctx, q.Workspace)
	if err != nil {
		return agent.HistoryPage{}, err
	}
	defer h.close()
	if !h.list {
		return agent.HistoryPage{}, agent.ErrHistoryUnsupported
	}
	sessions, next, err := h.page(q.Workspace, string(q.Cursor))
	if err != nil {
		return agent.HistoryPage{}, err
	}
	page := agent.HistoryPage{Next: agent.HistoryCursor(next)}
	for _, s := range sessions {
		if s.SessionID != "" && sameDir(q.Workspace, s.Cwd) {
			page.Sessions = append(page.Sessions, a.historySession(s))
		}
	}
	if skipped := len(sessions) - len(page.Sessions); skipped > 0 {
		h.log.Info("ACP sessions not of the workspace skipped", "count", skipped)
	}
	slices.SortStableFunc(page.Sessions, func(x, y agent.HistorySession) int { return y.ActiveAt.Compare(x.ActiveAt) })
	return page, nil
}

// historySession is s as told. Its ID counts only within this registered
// Agent: nothing shows that others name the same sessions.
func (a *Agent) historySession(s listed) agent.HistorySession {
	at, _ := time.Parse(time.RFC3339, s.UpdatedAt) // zero when not told
	return agent.HistorySession{ID: s.SessionID, Source: agent.HistorySource{Agent: a.kind}, Workspace: s.Cwd, Title: s.Title, ActiveAt: at}
}

// ReadHistory loads the session in a process of its own. It hands nothing
// over before all was read, checked and the process has ended.
func (a *Agent) ReadHistory(ctx context.Context, ref agent.HistoryRef, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	if ref.ID == "" {
		return agent.HistoryResult{}, agent.ErrHistoryNotFound
	}
	h, err := a.openHistory(ctx, ref.Workspace)
	if err != nil {
		return agent.HistoryResult{}, err
	}
	defer h.close()
	found, err := h.read(ref)
	h.session.Close() // the reader has ended: the replay is this goroutine's now
	if err == nil {
		err = h.ended() // what the Agent asked as it was closing counts too
	}
	if err != nil {
		return agent.HistoryResult{}, err
	}
	items, err := h.replay.history()
	if err != nil {
		return agent.HistoryResult{}, err
	}
	version, err := versionOf(items)
	if err != nil {
		return agent.HistoryResult{}, err
	}
	if found.Title == "" {
		found.Title = h.replay.title
	}
	for batch := range slices.Chunk(items, historyBatch) {
		if err := ctx.Err(); err != nil {
			return agent.HistoryResult{}, err
		}
		if err := yield(batch); err != nil {
			return agent.HistoryResult{}, err
		}
	}
	return agent.HistoryResult{Session: a.historySession(found), Version: version}, ctx.Err()
}

// read verifies the session, loads it, and verifies that this left it as
// the list told it.
func (h *reading) read(ref agent.HistoryRef) (listed, error) {
	if !h.support.Read {
		return listed{}, agent.ErrHistoryUnsupported
	}
	if !h.list {
		// Only the Agent can tell whether it has the session, and here: it is
		// known to refuse another directory's. It must not read the ID, which
		// may be typed, as a path.
		if strings.ContainsAny(ref.ID, "/\\:\x00") || strings.Contains(ref.ID, "..") {
			return listed{}, agent.ErrHistoryNotFound
		}
		h.expect(ref.ID)
		return listed{SessionID: ref.ID, Cwd: ref.Workspace}, h.load(ref.Workspace)
	}
	h.expect(ref.ID)
	before, err := h.find(ref.Workspace, ref.ID)
	if err != nil {
		return listed{}, err
	}
	if !sameDir(ref.Workspace, before.Cwd) {
		return listed{}, agent.ErrHistoryWorkspace
	}
	if err := h.load(ref.Workspace); err != nil {
		return listed{}, err
	}
	after, err := h.find(ref.Workspace, ref.ID)
	if errors.Is(err, agent.ErrHistoryNotFound) || err == nil && after != before {
		return listed{}, agent.ErrHistoryChanging
	}
	return after, err
}

// versionOf is a digest of the whole conversation, put together: how it was
// split into chunks does not count.
func versionOf(items []agent.HistoryItem) (agent.HistoryVersion, error) {
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	for _, item := range items {
		if err := enc.Encode(item); err != nil {
			return "", fmt.Errorf("%w: an entry cannot be encoded", agent.ErrHistoryUnreliable)
		}
	}
	return agent.HistoryVersion(hex.EncodeToString(sum.Sum(nil))), nil
}

// sameDir reports whether the directory an Agent told is the workspace, or
// what its links lead to, as OpenCode tells it. The told path is compared
// only, never opened.
func sameDir(workspace, told string) bool {
	if !filepath.IsAbs(told) {
		return false
	}
	same := func(dir string) bool {
		x, y := filepath.Clean(dir), filepath.Clean(told)
		return x == y || runtime.GOOS == "windows" && strings.EqualFold(x, y)
	}
	if same(workspace) {
		return true
	}
	real, err := filepath.EvalSymlinks(workspace)
	return err == nil && same(real)
}
