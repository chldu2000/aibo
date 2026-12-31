package workbench_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/chldu2000/aibo/internal/workbench"
)

var discoveryNow = time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)

// allHistory is an Agent that offers everything of its history.
var allHistory = agent.HistorySupport{List: true, Archived: true, Read: true, Resume: true}

// discovered is a HistoryDiscovery whose changes a test waits for.
type discovered struct {
	*workbench.HistoryDiscovery
	changes chan struct{}
}

func discover(t *testing.T, b *bench) *discovered {
	t.Helper()
	changes := make(chan struct{}, 1)
	d := b.DiscoverHistory(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	})
	t.Cleanup(d.Close)
	return &discovered{d, changes}
}

// settled waits until neither the source nor a preview is being read.
func (d *discovered) settled(t *testing.T) workbench.HistoryState {
	t.Helper()
	guard := time.After(time.Minute)
	for {
		if st := d.State(); !st.Loading && !st.Preview.Loading {
			return st
		}
		select {
		case <-d.changes:
		case <-guard:
			t.Fatal("timed out waiting for the history")
		}
	}
}

func (d *discovered) choose(t *testing.T, ws model.Workspace) workbench.HistoryState {
	t.Helper()
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind})
	return d.settled(t)
}

func (d *discovered) look(t *testing.T, id string) workbench.HistoryPreviewState {
	t.Helper()
	d.Preview(id)
	return d.settled(t).Preview
}

func candidateIDs(st workbench.HistoryState) []string {
	ids := []string{}
	for _, c := range st.Candidates {
		ids = append(ids, c.Session.ID)
	}
	return ids
}

// listedSession is one of the fake's, active some minutes after discoveryNow.
func listedSession(id, dir string, minutes int) agent.HistorySession {
	return agent.HistorySession{ID: id, Source: agent.HistorySource{Agent: fake.Kind}, Workspace: dir, Title: "about " + id,
		ActiveAt: discoveryNow.Add(time.Duration(minutes) * time.Minute)}
}

func readSession(s agent.HistorySession, items ...agent.HistoryItem) fake.HistoryRead {
	return fake.HistoryRead{Batches: [][]agent.HistoryItem{items}, Result: agent.HistoryResult{Session: s, Version: "v1"}}
}

// discoveryBench is a workbench with the workspaces "w" and "elsewhere". The
// session "managed" in elsewhere had the native session "old" and has "now";
// "twin" is another Agent's, with the native session "same".
func discoveryBench(t *testing.T) (*bench, model.Workspace) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := model.Workspace{ID: "w", Path: t.TempDir(), CreatedAt: discoveryNow}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.AddWorkspace(ws))
	must(st.AddWorkspace(model.Workspace{ID: "elsewhere", Path: t.TempDir(), CreatedAt: discoveryNow}))
	must(st.CreateSession(model.Session{ID: "managed", WorkspaceID: "elsewhere", Agent: fake.Kind, CreatedAt: discoveryNow, ActiveAt: discoveryNow}))
	must(st.AddNativeSession("managed", "old", discoveryNow))
	must(st.AddNativeSession("managed", "now", discoveryNow))
	must(st.CreateSession(model.Session{ID: "twin", WorkspaceID: "w", Agent: "other", CreatedAt: discoveryNow, ActiveAt: discoveryNow}))
	must(st.AddNativeSession("twin", "same", discoveryNow))
	must(st.Close())
	b := open(t, dir, nil)
	t.Cleanup(func() { b.Close() })
	return b, ws
}

func TestHistoryDiscoveryFilters(t *testing.T) {
	b, ws := discoveryBench(t)
	noDir := listedSession("no-dir", "", 1)
	foreign := listedSession("foreign", ws.Path, 1)
	foreign.Source.Agent = "other"
	unasked := listedSession("unasked", ws.Path, 1)
	unasked.Source.Agent = ""
	untimed := listedSession("untimed", ws.Path, 0)
	untimed.ActiveAt = time.Time{}
	b.fake.SetHistory(fake.History{Support: allHistory, Pages: []fake.HistoryPage{
		{Sessions: []agent.HistorySession{
			listedSession("now", ws.Path, 9), listedSession("old", ws.Path, 8), noDir, foreign, unasked,
			listedSession("relative", ".", 7), listedSession("within", filepath.Join(ws.Path, "sub"), 7),
			listedSession("above", filepath.Dir(ws.Path), 7), listedSession("worktree", ws.Path+"-worktree", 7),
			listedSession("../escape", ws.Path, 7), listedSession("", ws.Path, 7),
		}},
		{},
		{Sessions: []agent.HistorySession{untimed, listedSession("early", ws.Path+string(filepath.Separator), 1), listedSession("same", ws.Path, 5)}},
		{Sessions: []agent.HistorySession{listedSession("early", ws.Path, 1), listedSession("late", ws.Path, 3)}},
	}})

	d := discover(t, b)
	if n := len(b.fake.HistoryLists()); n != 0 {
		t.Fatalf("asked %d times before the user did", n)
	}
	st := d.choose(t, ws)
	if got := candidateIDs(st); st.Err != nil || !st.More || !slices.Equal(got, []string{"same", "early", "untimed"}) {
		t.Fatalf("candidates = %v, more = %v, err = %v", got, st.More, st.Err)
	}
	if got := st.Candidates[0].Suspected; !slices.Equal(got, []string{"twin"}) {
		t.Errorf("suspected = %v", got)
	}
	if len(st.Candidates[1].Suspected) != 0 {
		t.Errorf("suspected = %v", st.Candidates[1].Suspected)
	}
	lists := b.fake.HistoryLists()
	if len(lists) != 3 || lists[0].Workspace != ws.Path || lists[0].Archived {
		t.Errorf("queries = %+v", lists)
	}

	d.More()
	st = d.settled(t)
	if got := candidateIDs(st); st.More || !slices.Equal(got, []string{"same", "late", "early", "untimed"}) {
		t.Errorf("candidates = %v, more = %v", got, st.More)
	}
	d.More()
	if d.settled(t); len(b.fake.HistoryLists()) != 4 {
		t.Error("asked again after the last page")
	}
}

func TestHistoryDiscoveryWindowsPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows writes one directory in several ways")
	}
	b, ws := discoveryBench(t)
	b.fake.SetHistory(fake.History{Support: allHistory, Pages: []fake.HistoryPage{{Sessions: []agent.HistorySession{
		listedSession("case", strings.ToUpper(ws.Path), 4), listedSession("slashes", filepath.ToSlash(ws.Path), 3),
		listedSession("long", `\\?\`+ws.Path, 2), listedSession("share", `\\localhost\share`, 1),
		listedSession(`C:file`, ws.Path, 1), listedSession(`a\b`, ws.Path, 1),
	}}}})
	if got := candidateIDs(discover(t, b).choose(t, ws)); !slices.Equal(got, []string{"case", "slashes", "long"}) {
		t.Errorf("candidates = %v", got)
	}
}

func TestHistoryDiscoveryArchived(t *testing.T) {
	b, ws := discoveryBench(t)
	archived := listedSession("archived", ws.Path, 1)
	archived.Archived = true
	pages := []fake.HistoryPage{{Sessions: []agent.HistorySession{archived}}}
	b.fake.SetHistory(fake.History{Support: allHistory, Pages: pages})
	d := discover(t, b)
	if st := d.choose(t, ws); len(st.Candidates) != 0 || st.More || st.Err != nil {
		t.Errorf("state = %+v", st)
	}
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind, Archived: true})
	if got := candidateIDs(d.settled(t)); !slices.Equal(got, []string{"archived"}) {
		t.Errorf("candidates = %v", got)
	}
	// An Agent that has no archive is not asked for it.
	b.fake.SetHistory(fake.History{Support: agent.HistorySupport{List: true, Read: true}, Pages: pages})
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind, Archived: true})
	if st := d.settled(t); st.Err != nil || len(st.Candidates) != 0 {
		t.Errorf("state = %+v", st)
	}
}

func TestHistoryDiscoverySupport(t *testing.T) {
	b, ws := discoveryBench(t)
	d := discover(t, b)
	for _, c := range []struct {
		name    string
		script  fake.History
		want    error
		support agent.HistorySupport
	}{
		{"nothing", fake.History{}, agent.ErrHistoryUnsupported, agent.HistorySupport{}},
		{"list only", fake.History{Support: agent.HistorySupport{List: true, ReadUnsafe: true}}, agent.ErrHistoryUnsupported, agent.HistorySupport{List: true, ReadUnsafe: true}},
		{"by ID only", fake.History{Support: agent.HistorySupport{Read: true}}, nil, agent.HistorySupport{Read: true}},
		{"signed out", fake.History{SupportErr: agent.ErrNotLoggedIn}, agent.ErrNotLoggedIn, agent.HistorySupport{}},
	} {
		b.fake.SetHistory(c.script)
		st := d.choose(t, ws)
		if !errors.Is(st.Err, c.want) || st.Support != c.support || st.More {
			t.Errorf("%s: state = %+v", c.name, st)
		}
	}
	if n := len(b.fake.HistoryLists()); n != 0 {
		t.Errorf("listed %d times what cannot be listed or imported", n)
	}
	d.Select(workbench.HistoryChoice{WorkspaceID: "none", Agent: fake.Kind})
	if st := d.settled(t); !errors.Is(st.Err, workbench.ErrNoSuchWorkspace) {
		t.Errorf("err = %v", st.Err)
	}
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: "none"})
	if st := d.settled(t); !errors.Is(st.Err, workbench.ErrUnknownAgent) {
		t.Errorf("err = %v", st.Err)
	}
}

// A list that breaks off keeps what it found, and goes on where it was.
func TestHistoryDiscoveryInterrupted(t *testing.T) {
	b, ws := discoveryBench(t)
	script := func(err error) fake.History {
		return fake.History{Support: allHistory, Pages: []fake.HistoryPage{
			{Sessions: []agent.HistorySession{listedSession("first", ws.Path, 2)}},
			{Sessions: []agent.HistorySession{listedSession("second", ws.Path, 1)}, Err: err},
		}}
	}
	b.fake.SetHistory(script(agent.ErrHistoryInterrupted))
	d := discover(t, b)
	d.choose(t, ws)
	d.More()
	if st := d.settled(t); !errors.Is(st.Err, agent.ErrHistoryInterrupted) || !st.More || !slices.Equal(candidateIDs(st), []string{"first"}) {
		t.Fatalf("state = %+v", st)
	}
	b.fake.SetHistory(script(nil))
	d.More()
	if st := d.settled(t); st.Err != nil || st.More || !slices.Equal(candidateIDs(st), []string{"first", "second"}) {
		t.Errorf("state = %+v", st)
	}
}

func TestHistoryPreview(t *testing.T) {
	b, ws := discoveryBench(t)
	var items []agent.HistoryItem
	for i := 1; i <= 12; i++ {
		items = append(items, historyUser("", fmt.Sprintf("message %d", i)))
	}
	items = append(items, agent.HistoryItem{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapUnavailable}})
	running := listedSession("running", ws.Path, 1)
	running.Activity = agent.HistoryRunning
	b.fake.SetHistory(fake.History{Support: agent.HistorySupport{Read: true}, Reads: map[string]fake.HistoryRead{
		"long":    readSession(listedSession("long", ws.Path, 1), items...),
		"running": readSession(running, historyUser("", "hello")),
		"same":    readSession(listedSession("same", ws.Path, 1), historyUser("", "hello")),
	}})
	d := discover(t, b)
	d.choose(t, ws)
	before := b.Sessions()

	got := d.look(t, "  long ")
	p := got.Result
	if got.Err != nil || p == nil {
		t.Fatalf("preview = %+v", got)
	}
	if p.Total != 12 || len(p.Head) != 5 || len(p.Tail) != 5 || p.Head[0].Text != "message 1" || p.Tail[4].Seq != 12 {
		t.Errorf("head = %+v, tail = %+v, total = %d", p.Head, p.Tail, p.Total)
	}
	if len(p.Gaps) != 1 || p.Version != "v1" || p.Boundary == "" || p.Support.Resume || p.WorkspaceID != ws.ID {
		t.Errorf("preview = %+v", p)
	}
	if pick, err := p.Confirm(false); err != nil || pick.NativeID != "long" || pick.Version != "v1" || pick.Boundary != p.Boundary || pick.Source.Agent != fake.Kind {
		t.Errorf("pick = %+v, %v", pick, err)
	}

	p = d.look(t, "running").Result
	if p == nil || len(p.Head) != 1 || p.Tail != nil {
		t.Fatalf("preview = %+v", p)
	}
	if _, err := p.Confirm(true); !errors.Is(err, workbench.ErrHistoryRunning) {
		t.Errorf("err = %v", err)
	}

	p = d.look(t, "same").Result
	if p == nil || !slices.Equal(p.Suspected, []string{"twin"}) {
		t.Fatalf("preview = %+v", p)
	}
	if _, ok := b.Session(p.Suspected[0]); !ok {
		t.Error("the suspected session cannot be opened")
	}
	if _, err := p.Confirm(false); !errors.Is(err, workbench.ErrHistorySuspected) {
		t.Errorf("err = %v", err)
	}
	if pick, err := p.Confirm(true); err != nil || !slices.Equal(pick.Suspected, []string{"twin"}) {
		t.Errorf("pick = %+v, %v", pick, err)
	}

	if len(b.Sessions()) != len(before) || len(b.fake.Starts()) != 0 {
		t.Error("previewing left a session, or started one")
	}
}

func TestHistoryPreviewRefuses(t *testing.T) {
	b, ws := discoveryBench(t)
	hello := historyUser("", "hello")
	foreign := listedSession("foreign", ws.Path, 1)
	foreign.Source.Agent = "other"
	unversioned := readSession(listedSession("unversioned", ws.Path, 1), hello)
	unversioned.Result.Version = ""
	broken := readSession(listedSession("broken", ws.Path, 1), hello)
	broken.Err = agent.ErrHistoryInterrupted
	b.fake.SetHistory(fake.History{Support: allHistory, Reads: map[string]fake.HistoryRead{
		"no-dir":      readSession(listedSession("no-dir", "", 1), hello),
		"within":      readSession(listedSession("within", filepath.Join(ws.Path, "sub"), 1), hello),
		"worktree":    readSession(listedSession("worktree", ws.Path+"-worktree", 1), hello),
		"empty":       readSession(listedSession("empty", ws.Path, 1)),
		"tools":       readSession(listedSession("tools", ws.Path, 1), historyCall("t", "shell", `{}`), historyResult("t", "out")),
		"swapped":     readSession(listedSession("long", ws.Path, 1), hello),
		"foreign":     readSession(foreign, hello),
		"unversioned": unversioned,
		"broken":      broken,
		// Its source writes the ID as the managed session has it.
		"OLD": readSession(listedSession("old", ws.Path, 1), hello),
	}})
	d := discover(t, b)
	d.choose(t, ws)

	for _, id := range []string{"", " ", ".", "..", "../a", "a/b", `a\b`, "/etc/passwd", `C:\a`, "c:a", "~", "~user", "a\x00b", "a\nb", strings.Repeat("a", 513)} {
		if got := d.look(t, id); !errors.Is(got.Err, workbench.ErrNativeIDForm) || got.Result != nil {
			t.Errorf("%q: preview = %+v", id, got)
		}
	}
	managed := func(id string) {
		t.Helper()
		var err *workbench.HistoryManagedError
		if got := d.look(t, id); !errors.As(got.Err, &err) || err.SessionID != "managed" || got.Result != nil {
			t.Errorf("%s: preview = %+v", id, got)
		}
	}
	managed("now")
	managed("old")
	if reads := b.fake.HistoryReads(); len(reads) != 0 {
		t.Errorf("read %+v", reads)
	}
	managed("OLD")

	for id, want := range map[string]error{
		"no-dir": agent.ErrHistoryWorkspace, "within": agent.ErrHistoryWorkspace, "worktree": agent.ErrHistoryWorkspace,
		"empty": agent.ErrHistoryEmpty, "tools": agent.ErrHistoryEmpty, "swapped": agent.ErrHistoryUnreliable, "foreign": agent.ErrHistoryUnreliable,
		"unversioned": agent.ErrHistoryUnreliable, "broken": agent.ErrHistoryInterrupted, "gone": agent.ErrHistoryNotFound,
	} {
		if got := d.look(t, id); !errors.Is(got.Err, want) || got.Result != nil {
			t.Errorf("%s: preview = %+v, want %v", id, got, want)
		}
	}
}

// asking waits until n lists and readings are under way.
func asking(t *testing.T, f *fake.Agent, n int) {
	t.Helper()
	for end := time.Now().Add(time.Minute); f.OpenHistories() != n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d histories are open, want %d", f.OpenHistories(), n)
		}
	}
}

func TestHistoryDiscoveryCancels(t *testing.T) {
	b, ws := discoveryBench(t)
	b.fake.SetHistory(fake.History{Support: allHistory,
		Pages: []fake.HistoryPage{{Sessions: []agent.HistorySession{listedSession("a", ws.Path, 1)}}},
		Reads: map[string]fake.HistoryRead{"a": readSession(listedSession("a", ws.Path, 1), historyUser("", "hello"))},
	})
	d := discover(t, b)
	release := b.fake.HoldHistory()
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind})
	asking(t, b.fake, 1)
	// The workbench goes on meanwhile.
	if len(b.Sessions()) != 2 {
		t.Error("sessions are missing")
	}
	d.Cancel()
	asking(t, b.fake, 0)
	if st := d.State(); st.Loading || st.Choice != (workbench.HistoryChoice{}) || st.Err != nil {
		t.Errorf("state = %+v", st)
	}
	release()

	d.choose(t, ws)
	release = b.fake.HoldHistory()
	d.Preview("a")
	asking(t, b.fake, 1)
	d.ClosePreview()
	asking(t, b.fake, 0)
	if st := d.State(); st.Preview != (workbench.HistoryPreviewState{}) || len(st.Candidates) != 1 {
		t.Errorf("state = %+v", st)
	}
	d.Preview("a")
	asking(t, b.fake, 1)
	d.Close()
	asking(t, b.fake, 0)
	release()
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind})
	if st := d.State(); st.Loading {
		t.Error("a closed discovery asks")
	}
	if len(b.Sessions()) != 2 {
		t.Error("canceling left a session")
	}
}

// Closing the workbench does not wait for a source that says nothing.
func TestHistoryDiscoveryWorkbenchCloses(t *testing.T) {
	b, ws := discoveryBench(t)
	b.fake.SetHistory(fake.History{Support: allHistory})
	release := b.fake.HoldHistory()
	defer release()
	d := discover(t, b)
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind})
	asking(t, b.fake, 1)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if n := b.fake.OpenHistories(); n != 0 {
		t.Errorf("%d histories are open", n)
	}
}

// stubborn answers a list, or a reading, of "slow" only once held closes, as
// if it had not been canceled.
type stubborn struct {
	*fake.Agent
	slow    string // a workspace, or a native ID
	entered chan struct{}
	held    chan struct{}
}

func (a *stubborn) wait(what string) {
	if what == a.slow {
		a.entered <- struct{}{}
		<-a.held
	}
}

func (a *stubborn) ListHistory(_ context.Context, q agent.HistoryQuery) (agent.HistoryPage, error) {
	a.wait(q.Workspace)
	return agent.HistoryPage{Sessions: []agent.HistorySession{listedSession("of "+filepath.Base(q.Workspace), q.Workspace, 1)}}, nil
}

func (a *stubborn) ReadHistory(_ context.Context, ref agent.HistoryRef, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	a.wait(ref.ID)
	err := yield([]agent.HistoryItem{historyUser("", "in "+ref.ID)})
	return agent.HistoryResult{Session: listedSession(ref.ID, ref.Workspace, 1), Version: "v1"}, err
}

// What comes of a source or a preview after it was left is not shown, even
// when the Agent pays no heed to being canceled.
func TestHistoryDiscoveryDropsLateResults(t *testing.T) {
	b, ws := discoveryBench(t)
	next, _ := b.Workspace("elsewhere")
	b.fake.SetHistory(fake.History{Support: allHistory})
	late := func(slow string) *stubborn {
		a := &stubborn{b.fake, slow, make(chan struct{}, 1), make(chan struct{})}
		b.RegisterAgent(a)
		return a
	}

	a := late(ws.Path)
	d := discover(t, b)
	d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: fake.Kind})
	<-a.entered
	want := []string{"of " + filepath.Base(next.Path)}
	if st := d.choose(t, next); !slices.Equal(candidateIDs(st), want) {
		t.Fatalf("candidates = %v", candidateIDs(st))
	}
	close(a.held)

	a = late("slow")
	d.choose(t, next)
	d.Preview("slow")
	<-a.entered
	if p := d.look(t, "quick").Result; p == nil || p.Head[0].Text != "in quick" {
		t.Fatalf("preview = %+v", p)
	}
	close(a.held)

	b.Close() // waits for both that were left
	st := d.State()
	if !slices.Equal(candidateIDs(st), want) || st.Preview.ID != "quick" || st.Preview.Result == nil || st.Preview.Result.Session.ID != "quick" {
		t.Errorf("state = %+v", st)
	}
}
