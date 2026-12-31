package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Codex's native history (agent.HistoryProvider), read with an app-server of
// its own: thread/list finds threads, thread/read tells of one, and
// thread/turns/list pages through its turns. None of them resumes a thread.

const (
	// historyTurns is how many turns a page asks for: few, as a turn comes
	// with all its output, and images, in one line.
	historyTurns = 4
	// historyListMax is the most threads a page asks for.
	historyListMax = 100
	// historyTitle is the most runes of a title taken from the first message.
	historyTitle = 100
)

// historyVersion is the first codex-cli whose thread/turns/list was seen to
// return whole turns (testdata/sidebar-children-0.172.0.jsonl). Before it only
// thread/read's includeTurns could tell them, which nothing shows to be whole:
// there is no falling back to it.
var historyVersion = [3]int{0, 172, 0}

// threadID is the form of a thread's ID. What is not of it, as a path, never
// reaches Codex.
var threadID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// rpcError is an error the app-server answered with.
type rpcError struct {
	code    int
	message string
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s（%d）", e.message, e.code) }

// historyUse is the state of a server that only reads history. It is guarded
// by the server's mu.
type historyUse struct {
	onlyHistory bool
	asked       string // the first request the server made, which was refused
}

// refuseInHistory turns down a request made while history is read, when
// nothing may run and nobody is asked, and remembers it.
func (s *server) refuseInHistory(id json.RawMessage, method string) bool {
	s.mu.Lock()
	only := s.onlyHistory
	if only && s.asked == "" {
		s.asked = method
	}
	s.mu.Unlock()
	if only {
		s.send(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "aibo is only reading history"}})
	}
	return only
}

// finish ends a server without sessions, and returns once it is gone: at
// once when ctx ended.
func (s *server) finish(ctx context.Context) {
	s.stdin.Close()
	select {
	case <-s.exited:
	case <-ctx.Done():
		s.halt()
	case <-time.After(5 * time.Second):
		s.halt()
	}
}

// halt kills the server and waits for its end, though not for ever: a
// process it left behind may hold its output open.
func (s *server) halt() {
	s.stdin.Close()
	s.kill()
	select {
	case <-s.exited:
	case <-time.After(5 * time.Second):
	}
}

// HistorySupport asks the installed Codex for its version.
func (a *Agent) HistorySupport(ctx context.Context, _ string) (agent.HistorySupport, error) {
	srv, err := a.openHistory(ctx)
	if errors.Is(err, agent.ErrHistoryUnsupported) {
		return agent.HistorySupport{}, nil
	}
	if err != nil {
		return agent.HistorySupport{}, err
	}
	srv.finish(ctx)
	return agent.HistorySupport{List: true, Archived: true, Read: true, Resume: true}, ctx.Err()
}

// ListHistory lists the threads of q's workspace, the archived ones, which
// Codex lists apart, after all the others.
func (a *Agent) ListHistory(ctx context.Context, q agent.HistoryQuery) (agent.HistoryPage, error) {
	if !filepath.IsAbs(q.Workspace) {
		return agent.HistoryPage{}, agent.ErrHistoryWorkspace
	}
	at, err := historyCursorOf(q)
	if err != nil {
		return agent.HistoryPage{}, err
	}
	srv, err := a.openHistory(ctx)
	if err != nil {
		return agent.HistoryPage{}, err
	}
	defer srv.finish(ctx)
	return srv.listHistory(ctx, q, at)
}

// ReadHistory reads a thread's turns, oldest first.
func (a *Agent) ReadHistory(ctx context.Context, ref agent.HistoryRef, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	if !threadID.MatchString(ref.ID) {
		return agent.HistoryResult{}, agent.ErrHistoryNotFound
	}
	if !filepath.IsAbs(ref.Workspace) {
		return agent.HistoryResult{}, agent.ErrHistoryWorkspace
	}
	srv, err := a.openHistory(ctx)
	if err != nil {
		return agent.HistoryResult{}, err
	}
	defer srv.finish(ctx)
	return srv.readHistory(ctx, ref, a.historyLog(), yield)
}

func (a *Agent) historyLog() *slog.Logger {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.log == nil {
		return agent.Discard
	}
	return a.log
}

// openHistory starts an app-server to read history with; the caller finishes
// it. It writes no log: Codex may quote the records it reads in its stderr
// and its warnings.
func (a *Agent) openHistory(ctx context.Context) (*server, error) {
	a.mu.Lock()
	path, env := a.path, a.env
	a.mu.Unlock()
	if path == "" {
		return nil, agent.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	srv, err := startServer(ctx, path, env, agent.Discard, func(*server) {}, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if !readsHistory(srv.version) {
		srv.finish(ctx)
		return nil, fmt.Errorf("%w: codex %q", agent.ErrHistoryUnsupported, srv.version)
	}
	srv.mu.Lock()
	srv.onlyHistory = true
	srv.mu.Unlock()
	return srv, nil
}

// readsHistory reports whether version is historyVersion or later. Later ones
// are not taken at their word: every page is checked.
func readsHistory(version string) bool {
	version, _, _ = strings.Cut(version, "-")
	parts := strings.Split(version, ".")
	if len(parts) != len(historyVersion) {
		return false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < historyVersion[i] {
			return false
		}
		if n > historyVersion[i] {
			return true
		}
	}
	return true
}

// historyCall is call with the errors of a HistoryProvider. They carry
// neither Codex's words nor the answer, which may quote the history.
func (s *server) historyCall(ctx context.Context, method string, params map[string]any, out any) error {
	err := s.call(ctx, method, params, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	asked := s.asked
	s.mu.Unlock()
	if asked != "" {
		return fmt.Errorf("%w: %s", agent.ErrHistoryUnsafe, asked)
	}
	if err == nil {
		return nil
	}
	var refused *rpcError
	if errors.As(err, &refused) {
		kind := agent.ErrHistoryInterrupted
		switch {
		case refused.code == -32601:
			kind = agent.ErrHistoryUnsupported
		case method == "thread/read" && (refused.code == -32600 || refused.code == -32602):
			// The request is well formed: what is invalid is the ID.
			kind = agent.ErrHistoryNotFound
		}
		return fmt.Errorf("%w: %s: error %d", kind, method, refused.code)
	}
	var syntax *json.SyntaxError
	var mistyped *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &mistyped) {
		return fmt.Errorf("%w: %s: an answer of another form", agent.ErrHistoryUnreliable, method)
	}
	return fmt.Errorf("%w: %s: no answer", agent.ErrHistoryInterrupted, method)
}

// historyThread is what the adapter reads of a Thread.
type historyThread struct {
	ID                                 string
	ParentThreadID, AttachedToThreadID string
	Ephemeral                          bool
	Cwd, Name, Preview, HistoryMode    string
	CreatedAt, UpdatedAt, RecencyAt    int64
	Source                             json.RawMessage
	Status                             struct{ Type string }
}

// origin is the program that made the thread, and whether the thread is a
// subagent's: Codex tells either in its source.
func (t historyThread) origin() (client string, sub bool) {
	if json.Unmarshal(t.Source, &client) == nil {
		return client, false
	}
	var o struct {
		Custom   string
		SubAgent json.RawMessage
	}
	json.Unmarshal(t.Source, &o)
	return o.Custom, o.SubAgent != nil
}

// own reports whether the thread is a session of its own: no subagent's, not
// attached to another, and kept.
func (t historyThread) own() bool {
	_, sub := t.origin()
	return !sub && t.ParentThreadID == "" && t.AttachedToThreadID == "" && !t.Ephemeral
}

func (t historyThread) session(archived bool) agent.HistorySession {
	client, _ := t.origin()
	s := agent.HistorySession{ID: t.ID, Source: agent.HistorySource{Agent: Kind, Client: client}, Workspace: t.Cwd,
		Title: t.title(), CreatedAt: unixTime(t.CreatedAt), ActiveAt: unixTime(t.RecencyAt), Archived: archived}
	if s.ActiveAt.IsZero() {
		s.ActiveAt = unixTime(t.UpdatedAt)
	}
	switch t.Status.Type {
	case "active":
		s.Activity = agent.HistoryRunning
	case "idle":
		s.Activity = agent.HistoryIdle
	}
	// notLoaded says only that this app-server does not run it: another may.
	return s
}

// title is the thread's name, or, as few have one, the first line of its
// first message, which Codex's own list shows too.
func (t historyThread) title() string {
	if name := strings.TrimSpace(t.Name); name != "" {
		return name
	}
	line, _, _ := strings.Cut(strings.TrimSpace(t.Preview), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > historyTitle {
		line = string(r[:historyTitle]) + "…"
	}
	return line
}

func unixTime(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// historyDirs are the ways Codex may have written down a workspace, by whose
// exact text it filters: as given, with its links resolved, and on Windows
// with the drive's letter in either case.
func historyDirs(workspace string) []string {
	dirs := []string{filepath.Clean(workspace)}
	if real, err := filepath.EvalSymlinks(workspace); err == nil {
		dirs = append(dirs, real)
	}
	if runtime.GOOS == "windows" {
		for _, d := range slices.Clone(dirs) {
			if len(d) > 1 && d[1] == ':' {
				dirs = append(dirs, strings.ToUpper(d[:1])+d[1:], strings.ToLower(d[:1])+d[1:])
			}
		}
	}
	var out []string
	for _, d := range dirs {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// inDirs reports whether cwd, as a thread tells it, is one of dirs. It
// compares text only: a path out of a record is not looked up.
func inDirs(cwd string, dirs []string) bool {
	if runtime.GOOS == "windows" {
		cwd = strings.TrimPrefix(cwd, `\\?\`)
	}
	if !filepath.IsAbs(cwd) {
		return false
	}
	cwd = filepath.Clean(cwd)
	return slices.ContainsFunc(dirs, func(d string) bool {
		return d == cwd || runtime.GOOS == "windows" && strings.EqualFold(d, cwd)
	})
}

// historyCursor is what a HistoryCursor holds: a place in the list of
// threads in use, or, after it, in that of the archived ones.
type historyCursor struct {
	Archived bool   `json:"archived,omitempty"`
	Native   string `json:"native,omitempty"`
}

func (c historyCursor) encode() agent.HistoryCursor {
	b, _ := json.Marshal(c)
	return agent.HistoryCursor(b)
}

func historyCursorOf(q agent.HistoryQuery) (historyCursor, error) {
	var c historyCursor
	if q.Cursor == "" {
		return c, nil
	}
	if json.Unmarshal([]byte(q.Cursor), &c) != nil || c == (historyCursor{}) || c.Archived && !q.Archived {
		return c, fmt.Errorf("%w: a cursor of another query", agent.ErrHistoryInterrupted)
	}
	return c, nil
}

func (s *server) listHistory(ctx context.Context, q agent.HistoryQuery, at historyCursor) (agent.HistoryPage, error) {
	dirs := historyDirs(q.Workspace)
	params := map[string]any{
		"cwd": dirs, "archived": at.Archived, "sortKey": "recency_at", "sortDirection": "desc",
		// Of every provider: left out, it may mean the current one. The kinds
		// of source are left out: Codex then lists its interactive clients.
		"modelProviders": []string{},
	}
	if at.Native != "" {
		params["cursor"] = at.Native
	}
	if q.Limit > 0 {
		params["limit"] = min(q.Limit, historyListMax)
	}
	var res struct {
		Data       *[]json.RawMessage
		NextCursor string
	}
	if err := s.historyCall(ctx, "thread/list", params, &res); err != nil {
		return agent.HistoryPage{}, err
	}
	if res.Data == nil {
		return agent.HistoryPage{}, fmt.Errorf("%w: thread/list told no threads", agent.ErrHistoryUnreliable)
	}
	if res.NextCursor != "" && res.NextCursor == at.Native {
		return agent.HistoryPage{}, fmt.Errorf("%w: thread/list repeats its cursor", agent.ErrHistoryInterrupted)
	}
	var page agent.HistoryPage
	for _, raw := range *res.Data {
		var t historyThread
		// One that cannot be told, or not to be of the workspace, is left out.
		if json.Unmarshal(raw, &t) != nil || !threadID.MatchString(t.ID) || !t.own() || !inDirs(t.Cwd, dirs) {
			continue
		}
		page.Sessions = append(page.Sessions, t.session(at.Archived))
	}
	switch {
	case res.NextCursor != "":
		page.Next = historyCursor{at.Archived, res.NextCursor}.encode()
	case q.Archived && !at.Archived:
		page.Next = historyCursor{Archived: true}.encode()
	}
	return page, nil
}

// historyThread reads what Codex tells of a thread, without its turns.
func (s *server) historyThread(ctx context.Context, id string) (historyThread, error) {
	var res struct{ Thread historyThread }
	if err := s.historyCall(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false}, &res); err != nil {
		return historyThread{}, err
	}
	if !strings.EqualFold(res.Thread.ID, id) {
		return historyThread{}, fmt.Errorf("%w: thread/read told of another thread", agent.ErrHistoryUnreliable)
	}
	return res.Thread, nil
}

// historyArchived asks whether a thread is archived, which only the list
// tells.
func (s *server) historyArchived(ctx context.Context, id string) (bool, error) {
	var res struct{ Data []struct{ ID string } }
	err := s.historyCall(ctx, "thread/list", map[string]any{
		"archived": true, "includedThreadIds": []string{id}, "modelProviders": []string{},
		"sourceKinds": []string{"cli", "vscode", "exec", "appServer", "unknown"},
	}, &res)
	if err != nil {
		return false, err
	}
	for _, t := range res.Data {
		if t.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// historyTurn is a turn of a page.
type historyTurn struct {
	ID, ItemsView, Status string
	Items                 []json.RawMessage
	digest                [sha256.Size]byte
}

// historyPage reads a page of turns, each with all its items.
func (s *server) historyPage(ctx context.Context, params map[string]any) (turns []historyTurn, next string, err error) {
	var res struct {
		Data       *[]json.RawMessage
		NextCursor string
	}
	if err := s.historyCall(ctx, "thread/turns/list", params, &res); err != nil {
		return nil, "", err
	}
	if res.Data == nil {
		return nil, "", fmt.Errorf("%w: thread/turns/list told no turns", agent.ErrHistoryUnreliable)
	}
	for _, raw := range *res.Data {
		var t historyTurn
		if json.Unmarshal(raw, &t) != nil || t.ID == "" || t.ItemsView != "full" || t.Items == nil {
			return nil, "", fmt.Errorf("%w: a turn is not told whole", agent.ErrHistoryUnreliable)
		}
		if t.digest, err = turnDigest(raw); err != nil {
			return nil, "", fmt.Errorf("%w: a turn cannot be read", agent.ErrHistoryUnreliable)
		}
		turns = append(turns, t)
	}
	return turns, res.NextCursor, nil
}

// turnDigest is a digest of a turn's content. It leaves out the IDs of the
// turn and its items: those Codex counts as it reads may differ the next time.
// What the IDs are good for, identityDigest adds to the version.
func turnDigest(raw json.RawMessage) ([sha256.Size]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var turn map[string]any
	if err := dec.Decode(&turn); err != nil {
		return [sha256.Size]byte{}, err
	}
	delete(turn, "id")
	delete(turn, "rootTurnId")
	items, _ := turn["items"].([]any)
	for _, it := range items {
		if it, ok := it.(map[string]any); ok {
			delete(it, "id")
		}
	}
	b, err := json.Marshal(turn) // sorts the keys
	return sha256.Sum256(b), err
}

func (s *server) readHistory(ctx context.Context, ref agent.HistoryRef, log *slog.Logger, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	var none agent.HistoryResult
	thread, err := s.historyThread(ctx, ref.ID)
	if err != nil {
		return none, err
	}
	if !inDirs(thread.Cwd, historyDirs(ref.Workspace)) {
		return none, agent.ErrHistoryWorkspace
	}
	if !thread.own() {
		return none, fmt.Errorf("%w: the thread is not a session of its own", agent.ErrHistoryUnsupported)
	}
	params := map[string]any{"threadId": thread.ID, "itemsView": "full", "sortDirection": "asc", "limit": historyTurns}
	r := newHistoryReader(log, thread.HistoryMode == "paginated")
	version, identity := sha256.New(), newIdentityDigest()
	cursors, ids := map[string]bool{}, map[string]bool{}
	var last historyTurn
	for {
		turns, next, err := s.historyPage(ctx, params)
		if err != nil {
			return none, err
		}
		for _, t := range turns {
			if ids[t.ID] {
				return none, fmt.Errorf("%w: a turn came twice", agent.ErrHistoryInterrupted)
			}
			ids[t.ID] = true
			r.readTurn(t)
			version.Write(t.digest[:])
			last = t
		}
		if batch := r.take(); len(batch) > 0 {
			identity.add(batch)
			if err := yield(batch); err != nil {
				return none, err
			}
		}
		if next == "" {
			break
		}
		if cursors[next] {
			return none, fmt.Errorf("%w: thread/turns/list repeats its cursor", agent.ErrHistoryInterrupted)
		}
		cursors[next] = true
		params = maps.Clone(params)
		params["cursor"] = next
	}
	if err := s.historyUnchanged(ctx, thread, last); err != nil {
		return none, err
	}
	if r.messages == 0 {
		return none, agent.ErrHistoryEmpty
	}
	archived, err := s.historyArchived(ctx, thread.ID)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, agent.ErrHistoryUnsafe) {
			return none, err
		}
		// The history is whole all the same.
		log.Warn("codex does not tell whether a thread is archived", "error", err.Error())
	}
	version.Write(identity.sum.Sum(nil))
	res := agent.HistoryResult{Session: thread.session(archived), Version: agent.HistoryVersion("1:" + hex.EncodeToString(version.Sum(nil)))}
	if last.Status == "inProgress" {
		res.Session.Activity = agent.HistoryRunning
	}
	return res, nil
}

// historyUnchanged checks that the thread is as it was when its reading
// began, and still ends with the turn read last: its times count only
// seconds.
func (s *server) historyUnchanged(ctx context.Context, before historyThread, last historyTurn) error {
	after, err := s.historyThread(ctx, before.ID)
	if err != nil {
		return err
	}
	turns, _, err := s.historyPage(ctx, map[string]any{"threadId": before.ID, "itemsView": "full", "sortDirection": "desc", "limit": 1})
	if err != nil {
		return err
	}
	var end historyTurn
	if len(turns) > 0 {
		end = turns[0]
	}
	if after.UpdatedAt != before.UpdatedAt || after.Cwd != before.Cwd || end.digest != last.digest {
		return agent.ErrHistoryChanging
	}
	return nil
}
