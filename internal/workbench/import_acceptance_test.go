package workbench_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/chldu2000/aibo/internal/workbench"
)

// The acceptance of importing sessions, from finding one to adding to it for
// the second time, across restarts. All of it runs offline, against the fake
// Agent: internal/contract has the same with the real ones.

// outsideSession is the native session "a", made outside aibo and not
// imported yet.
func outsideSession(t *testing.T, items ...agent.HistoryItem) *native {
	t.Helper()
	n := &native{support: allHistory}
	n.b = open(t, t.TempDir(), n.respond)
	t.Cleanup(func() { n.b.Close() })
	var err error
	if n.ws, err = n.b.AddWorkspace(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	n.add(items...)
	return n
}

// restart opens the workbench again. The source is out of reach until
// something is added to it, if only nothing.
func (n *native) restart(t *testing.T) {
	t.Helper()
	if err := n.b.Close(); err != nil {
		t.Fatal(err)
	}
	b := open(t, n.b.dir, n.respond)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.b = b
}

// sayElsewhere runs a turn in a session that is not the native session "a".
func (n *native) sayElsewhere(t *testing.T, id, text string) {
	t.Helper()
	deaf := func(on bool) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.deaf = on
	}
	deaf(true)
	defer deaf(false)
	n.b.say(t, id, text)
}

// resumed counts the starts that went on in a native session.
func resumed(b *bench, nativeID string) int {
	n := 0
	for _, o := range b.fake.Starts() {
		if o.ResumeID == nativeID {
			n++
		}
	}
	return n
}

// readAs reads a reference, with the tool calls, as the Agent of the session
// that has nativeID. That session must be connected.
func readAs(t *testing.T, b *bench, nativeID, ref string) string {
	t.Helper()
	for _, o := range slices.Backward(b.fake.Starts()) {
		if o.ResumeID == nativeID {
			text, isErr := call(t, o, "read_reference", map[string]any{"ref_id": ref, "include_tools": true})
			if isErr {
				t.Fatalf("read_reference: %s", text)
			}
			return text
		}
	}
	t.Fatalf("no session runs on %s", nativeID)
	return ""
}

// Made outside, imported, read and referenced offline, gone on with in aibo,
// then outside, and added to twice.
func TestAcceptanceImportLoop(t *testing.T) {
	n := outsideSession(t, historyUser("", "ask a"), historyCall("t", "ls", `{}`), historyResult("t", "files"), historyReply("", "answer a"))
	own, err := n.b.NewSession(n.ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	n.sayElsewhere(t, own.ID, "aibo's own")
	own, _ = n.b.Session(own.ID)

	// Only the outside session can be chosen, though the first page has none.
	a := listedSession("a", n.ws.Path, 1)
	n.b.fake.SetHistory(fake.History{Support: allHistory,
		Pages: []fake.HistoryPage{
			{Sessions: []agent.HistorySession{listedSession(own.NativeID(), n.ws.Path, 3)}},
			{Sessions: []agent.HistorySession{listedSession("elsewhere", t.TempDir(), 2), a}},
		},
		Reads: map[string]fake.HistoryRead{"a": readSession(a, slices.Clone(n.items)...)},
	})
	if st := discover(t, n.b).choose(t, n.ws); st.Err != nil || !slices.Equal(candidateIDs(st), []string{"a"}) {
		t.Fatalf("candidates = %v, %v", candidateIDs(st), st.Err)
	}
	x := importOne(t, n.b, n.ws, "a")
	if resumed(n.b, "a") != 0 {
		t.Error("importing resumed the native session")
	}

	// Offline.
	n.restart(t)
	const imported = "ask a||answer a"
	ms := n.b.messages(t, x.ID)
	if said(ms) != imported || ms[1].Tool == nil || !ms[1].Tool.Done || ms[1].Tool.Output != "files" {
		t.Fatalf("messages = %+v", ms)
	}
	if c := checked(t, n.b, x.ID, workbench.HistoryUnreadable); !errors.Is(c.Err, agent.ErrHistoryUnsupported) {
		t.Errorf("err = %v", c.Err)
	}
	ref, err := n.b.ReferenceRange(x.ID, 1, 3, own.ID)
	if err != nil {
		t.Fatal(err)
	}
	n.sayElsewhere(t, own.ID, "look at this")
	body := readAs(t, n.b, own.NativeID(), ref.ID)
	for _, want := range []string{"ask a", "files", "answer a"} {
		if !strings.Contains(body, want) {
			t.Errorf("the reference lacks %q:\n%s", want, body)
		}
	}

	// The source is back: aibo goes on in the same native session.
	n.add()
	n.b.say(t, x.ID, "here")
	marked(t, n.b, x.ID, 5)
	const continued = imported + "|here|re: here"
	if now, _ := n.b.Session(x.ID); !slices.Equal(now.NativeIDs, []string{"a"}) || resumed(n.b, "a") != 1 || said(n.b.messages(t, x.ID)) != continued {
		t.Errorf("session = %+v, messages %s", now, said(n.b.messages(t, x.ID)))
	}

	// Two turns outside, while aibo is closed.
	n.restart(t)
	n.add(append(exchange("there"), exchange("again")...)...)
	before := n.b.messages(t, x.ID)
	c := checked(t, n.b, x.ID, workbench.HistoryAdded)
	if c.Total != 4 || c.Updated != 0 {
		t.Errorf("check = %+v", c)
	}
	if got, err := n.b.AppendHistory(t.Context(), c); err != nil || got.From != 6 || got.To != 9 {
		t.Fatalf("appended = %+v, %v", got, err)
	}
	after := n.b.messages(t, x.ID)
	if len(after) != 9 || !reflect.DeepEqual(after[:5], before) {
		t.Errorf("messages = %+v, were %+v", after, before)
	}

	// The second time there is nothing.
	checked(t, n.b, x.ID, workbench.HistoryCurrent)
	if _, err := n.b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryStale) {
		t.Errorf("appending again: %v", err)
	}

	// The reference shows what it did, word for word.
	if now, ok := n.b.Reference(ref.ID); !ok || now.From != 1 || now.To != 3 || now.Brief != ref.Brief {
		t.Errorf("reference = %+v", now)
	}
	n.sayElsewhere(t, own.ID, "look again")
	if now := readAs(t, n.b, own.NativeID(), ref.ID); now != body {
		t.Errorf("the reference reads:\n%s\nand read:\n%s", now, body)
	}

	n.restart(t)
	n.add()
	checked(t, n.b, x.ID, workbench.HistoryCurrent)
	if got := said(n.b.messages(t, x.ID)); got != continued+"|there|re: there|again|re: again" {
		t.Errorf("messages = %s", got)
	}
	notes, err := n.b.ImportNotes(x.ID)
	if err != nil || len(notes.Spans) != 2 || notes.Spans[0].To != 3 || notes.Spans[1].From != 6 || notes.Spans[1].To != 9 {
		t.Errorf("notes = %+v, %v", notes, err)
	}
	if now, _ := n.b.Session(x.ID); !slices.Equal(now.NativeIDs, []string{"a"}) || len(n.b.Sessions()) != 2 {
		t.Errorf("session = %+v, of %d", now, len(n.b.Sessions()))
	}
}

// entrance is another registered Agent.
type entrance struct {
	*fake.Agent
	kind agent.Kind
}

func (e *entrance) Kind() agent.Kind { return e.kind }

// One native session seen through two Agents known to share a store is kept
// once. When that is not known, the user is asked, and an equal ID alone never
// makes two sessions one.
func TestAcceptanceEntrances(t *testing.T) {
	b, ws := importBench(t)
	enter := func(kind agent.Kind, space string) {
		s := listedSession("same", ws.Path, 1)
		s.Source = agent.HistorySource{Agent: kind, Store: space}
		a := &entrance{fake.New(echoes), kind}
		a.SetHistory(fake.History{Support: allHistory, Pages: []fake.HistoryPage{{Sessions: []agent.HistorySession{s}}},
			Reads: map[string]fake.HistoryRead{"same": readSession(s, historyUser("", "hello"), historyReply("", "hi from "+string(kind)))}})
		b.RegisterAgent(a)
	}
	enter("direct", "shared")
	enter("through-acp", "shared")
	enter("one", "")
	enter("two", "")
	d := discover(t, b)
	choose := func(kind agent.Kind) workbench.HistoryState {
		t.Helper()
		d.Select(workbench.HistoryChoice{WorkspaceID: ws.ID, Agent: kind})
		return d.settled(t)
	}
	look := func(kind agent.Kind) *workbench.HistoryPreview {
		t.Helper()
		choose(kind)
		got := d.look(t, "same")
		if got.Result == nil {
			t.Fatalf("%s: preview = %+v", kind, got)
		}
		return got.Result
	}
	pick := func(p *workbench.HistoryPreview, distinct bool) workbench.HistoryPick {
		t.Helper()
		out, err := p.Confirm(distinct)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Both confirmed before either was imported.
	got := b.ImportHistory(t.Context(), []workbench.HistoryPick{pick(look("direct"), false), pick(look("through-acp"), false)}, nil)
	outcomesAre(t, got, workbench.HistoryImported, workbench.HistoryExisting)
	x := got[0].SessionID
	if got[1].SessionID != x || len(b.Sessions()) != 1 {
		t.Errorf("results = %+v, %d sessions", got, len(b.Sessions()))
	}
	if st := choose("through-acp"); st.Err != nil || len(st.Candidates) != 0 {
		t.Errorf("state = %+v", st)
	}
	var managed *workbench.HistoryManagedError
	if p := d.look(t, "same"); !errors.As(p.Err, &managed) || managed.SessionID != x {
		t.Errorf("preview = %+v", p)
	}

	// Not known to be the same: only the user's word imports them.
	one, two := look("one"), look("two")
	for _, p := range []*workbench.HistoryPreview{one, two} {
		if !slices.Equal(p.Suspected, []string{x}) {
			t.Errorf("suspected = %v, want %s", p.Suspected, x)
		}
		if _, err := p.Confirm(false); !errors.Is(err, workbench.ErrHistorySuspected) {
			t.Errorf("err = %v", err)
		}
	}
	// By the time of the second there is a session the user was not shown.
	got = b.ImportHistory(t.Context(), []workbench.HistoryPick{pick(one, true), pick(two, true)}, nil)
	outcomesAre(t, got, workbench.HistoryImported, workbench.HistoryOutdated)
	if !errors.Is(got[1].Err, workbench.ErrHistorySuspected) {
		t.Errorf("err = %v", got[1].Err)
	}
	y := got[0].SessionID
	got = b.ImportHistory(t.Context(), []workbench.HistoryPick{pick(look("two"), true)}, nil)
	outcomesAre(t, got, workbench.HistoryImported)
	for id, kind := range map[string]agent.Kind{x: "direct", y: "one", got[0].SessionID: "two"} {
		if s, _ := b.Session(id); s.Agent != kind || said(b.messages(t, id)) != "hello|hi from "+string(kind) {
			t.Errorf("%s: session = %+v, messages %s", kind, s, said(b.messages(t, id)))
		}
	}
	if len(b.Sessions()) != 3 {
		t.Errorf("%d sessions", len(b.Sessions()))
	}
}

// A compacted session is imported with what it lacks, and added to past its
// next compaction. Once it branched off, the branch is kept beside it.
func TestAcceptanceCompactionAndBranch(t *testing.T) {
	compaction := func(summary string) agent.HistoryItem {
		return agent.HistoryItem{Kind: agent.HistoryCompaction, Text: summary}
	}
	start := []agent.HistoryItem{{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapCompacted}},
		compaction("the first summary"), historyUser("", "ask a"), historyReply("", "answer a")}
	n := outsideSession(t, start...)
	x := importOne(t, n.b, n.ws, "a")
	n.add(append([]agent.HistoryItem{compaction("the second summary")}, exchange("after")...)...)
	c := checked(t, n.b, x.ID, workbench.HistoryAdded)
	if c.Total != 2 || len(c.Markers) != 1 || len(c.Summaries) != 1 {
		t.Errorf("check = %+v", c)
	}
	if _, err := n.b.AppendHistory(t.Context(), c); err != nil {
		t.Fatal(err)
	}

	n.restart(t)
	n.add()
	checked(t, n.b, x.ID, workbench.HistoryCurrent)
	// The summaries are nobody's words.
	const history = "ask a|answer a|after|re: after"
	if got := said(n.b.messages(t, x.ID)); got != history {
		t.Errorf("messages = %s", got)
	}
	notes, err := n.b.ImportNotes(x.ID)
	if err != nil || len(notes.Gaps) != 1 || notes.Gaps[0].AfterSeq != 0 || notes.Gaps[0].Kind != agent.HistoryGapCompacted ||
		!slices.Equal(notes.Summaries, []model.ImportSummary{{AfterSeq: 0, Text: "the first summary"}, {AfterSeq: 2, Text: "the second summary"}}) {
		t.Errorf("notes = %+v, %v", notes, err)
	}
	var compacted []int
	for _, m := range n.b.Markers(x.ID) {
		if m.Kind == model.Compaction {
			compacted = append(compacted, m.AfterSeq)
		}
	}
	if !slices.Equal(compacted, []int{0, 2}) {
		t.Errorf("compactions after %v", compacted)
	}

	// Longer than what the session holds: it is not merely cut short.
	branched := append(slices.Clone(start[:3]), historyReply("", "another answer"))
	n.set(append(append(branched, exchange("branch")...), exchange("more")...)...)
	before := markOf(t, n.b, x.ID)
	c = checked(t, n.b, x.ID, workbench.HistoryConflict)
	if !errors.Is(c.Err, workbench.ErrHistoryRewritten) {
		t.Errorf("err = %v", c.Err)
	}
	branch, err := n.b.SnapshotHistory(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}

	n.restart(t)
	n.add()
	branch, _ = n.b.Session(branch.ID)
	if !branch.ReadOnly || len(branch.NativeIDs) != 0 || said(n.b.messages(t, branch.ID)) != "ask a|another answer|branch|re: branch|more|re: more" {
		t.Errorf("snapshot = %+v, messages %s", branch, said(n.b.messages(t, branch.ID)))
	}
	refusesAll(t, n.b, branch.ID)
	if now, _ := n.b.Session(x.ID); now.ReadOnly || !slices.Equal(now.NativeIDs, []string{"a"}) || said(n.b.messages(t, x.ID)) != history || markOf(t, n.b, x.ID) != before {
		t.Errorf("session = %+v, messages %s", now, said(n.b.messages(t, x.ID)))
	}
	// Only the user's word goes on in the native session, and only once.
	pending := held(t, n.b, x.ID, "go on", workbench.HistoryConflict)
	if err := n.b.ContinueHistory(checked(t, n.b, x.ID, workbench.HistoryConflict)); err != nil {
		t.Fatal(err)
	}
	if err := sendAgain(t, n.b, x.ID, pending); err != nil {
		t.Fatal(err)
	}
	if resumed(n.b, "a") != 1 || len(n.b.fake.Starts()) != 1 || said(n.b.messages(t, x.ID)) != history+"|go on|re: go on" {
		t.Errorf("starts = %+v, messages %s", n.b.fake.Starts(), said(n.b.messages(t, x.ID)))
	}
}

// A source that breaks off half way leaves nothing of what it told. Once it
// is back, all goes on from where it was.
func TestAcceptanceSourceDisconnects(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	b := n.b
	offer(b, allHistory, talk("b", n.ws))
	picks := confirmed(t, b, n.ws, "b")
	cut := talk("b", n.ws)
	cut.Err = agent.ErrHistoryInterrupted // after its items came
	offer(b, allHistory, cut)
	got := b.ImportHistory(t.Context(), picks, nil)
	outcomesAre(t, got, workbench.HistoryFailed)
	if !errors.Is(got[0].Err, agent.ErrHistoryInterrupted) || len(b.Sessions()) != 1 || b.fake.OpenHistories() != 0 {
		t.Errorf("results = %+v, %d sessions, %d histories open", got, len(b.Sessions()), b.fake.OpenHistories())
	}
	offer(b, allHistory, talk("b", n.ws))
	outcomesAre(t, b.ImportHistory(t.Context(), picks, nil), workbench.HistoryImported)

	before := markOf(t, b, x.ID)
	cut = readSession(listedSession("a", n.ws.Path, 9), append(slices.Clone(n.items), exchange("there")...)...)
	cut.Err = agent.ErrHistoryInterrupted
	offer(b, allHistory, cut)
	c := checked(t, b, x.ID, workbench.HistoryUnreadable)
	if !errors.Is(c.Err, agent.ErrHistoryInterrupted) || c.Total != 0 {
		t.Errorf("check = %+v", c)
	}
	if _, err := b.AppendHistory(t.Context(), c); !errors.Is(err, workbench.ErrHistoryChoice) {
		t.Errorf("appending: %v", err)
	}
	pending := held(t, b, x.ID, "go on", workbench.HistoryUnreadable)
	b.fake.SetHistory(fake.History{SupportErr: agent.ErrNotLoggedIn})
	if _, err := b.CheckHistory(t.Context(), x.ID); !errors.Is(err, agent.ErrNotLoggedIn) {
		t.Errorf("signed out: %v", err)
	}
	if markOf(t, b, x.ID) != before || said(b.messages(t, x.ID)) != "ask a||answer a" || len(b.fake.Starts()) != 0 {
		t.Error("the session changed, or was resumed")
	}

	n.add(exchange("there")...)
	if _, err := b.AppendHistory(t.Context(), checked(t, b, x.ID, workbench.HistoryAdded)); err != nil {
		t.Fatal(err)
	}
	if err := sendAgain(t, b, x.ID, pending); err != nil {
		t.Fatal(err)
	}
	if got := said(b.messages(t, x.ID)); got != "ask a||answer a|there|re: there|go on|re: go on" || resumed(b, "a") != 1 {
		t.Errorf("messages = %s, starts = %+v", got, b.fake.Starts())
	}
}

// failWrites makes the writes of the workbench in dir that match fail, as a
// full disk does, until mend. on is a trigger's event, as "INSERT ON messages".
func failWrites(t *testing.T, dir, on string) (mend func()) {
	t.Helper()
	exec := func(query string) {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile)+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`CREATE TRIGGER disk BEFORE ` + on + ` BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	return func() { t.Helper(); exec(`DROP TRIGGER disk`) }
}

// Wherever writing an import fails, nothing of it is left, also after a
// restart, and trying again makes one session.
func TestAcceptanceImportDiskErrors(t *testing.T) {
	for _, on := range []string{"INSERT ON sessions", "INSERT ON native_sessions", "INSERT ON imports",
		"INSERT ON messages WHEN NEW.seq = 3", "INSERT ON import_spans", "INSERT ON history_marks"} {
		t.Run(on, func(t *testing.T) {
			b, ws := importBench(t)
			offer(b, allHistory, talk("a", ws))
			picks := confirmed(t, b, ws, "a")
			mend := failWrites(t, b.dir, on)
			got := b.ImportHistory(t.Context(), picks, nil)
			outcomesAre(t, got, workbench.HistoryFailed)
			if !strings.Contains(got[0].Err.Error(), "disk full") || len(b.Sessions()) != 0 {
				t.Errorf("err = %v, %d sessions", got[0].Err, len(b.Sessions()))
			}
			mend()
			b.Close()

			b = open(t, b.dir, echoes)
			defer b.Close()
			if len(b.Sessions()) != 0 {
				t.Fatalf("%d sessions after a restart", len(b.Sessions()))
			}
			offer(b, allHistory, talk("a", ws))
			again := b.ImportHistory(t.Context(), append(slices.Clone(picks), picks...), nil)
			outcomesAre(t, again, workbench.HistoryImported, workbench.HistoryExisting)
			if len(b.Sessions()) != 1 || said(b.messages(t, again[0].SessionID)) != "ask a||answer a" {
				t.Errorf("%d sessions, messages %s", len(b.Sessions()), said(b.messages(t, again[0].SessionID)))
			}
		})
	}
}

// Likewise what is added: messages and boundary stay, or move together.
func TestAcceptanceAppendDiskErrors(t *testing.T) {
	for _, on := range []string{"INSERT ON messages WHEN NEW.seq = 5", "INSERT ON import_spans", "UPDATE OF active_at ON sessions", "UPDATE ON history_marks"} {
		t.Run(on, func(t *testing.T) {
			n, x := nativeBench(t, allHistory)
			n.add(append(exchange("there"), exchange("again")...)...)
			c := checked(t, n.b, x.ID, workbench.HistoryAdded)
			before := markOf(t, n.b, x.ID)
			unchanged := func(when string) {
				t.Helper()
				if markOf(t, n.b, x.ID) != before || said(n.b.messages(t, x.ID)) != "ask a||answer a" {
					t.Errorf("%s: mark %+v, messages %s", when, markOf(t, n.b, x.ID), said(n.b.messages(t, x.ID)))
				}
			}
			mend := failWrites(t, n.b.dir, on)
			if _, err := n.b.AppendHistory(t.Context(), c); err == nil || !strings.Contains(err.Error(), "disk full") {
				t.Errorf("err = %v", err)
			}
			unchanged("after the failure")
			mend()
			n.restart(t)
			unchanged("after a restart")

			n.add()
			if got, err := n.b.AppendHistory(t.Context(), checked(t, n.b, x.ID, workbench.HistoryAdded)); err != nil || got.From != 4 || got.To != 7 {
				t.Fatalf("appended = %+v, %v", got, err)
			}
			checked(t, n.b, x.ID, workbench.HistoryCurrent)
			if got := said(n.b.messages(t, x.ID)); got != "ask a||answer a|there|re: there|again|re: again" {
				t.Errorf("messages = %s", got)
			}
		})
	}
}

// Two windows adding the same add it once.
func TestAcceptanceAppendAtOnce(t *testing.T) {
	n, x := nativeBench(t, allHistory)
	n.add(exchange("there")...)
	c := checked(t, n.b, x.ID, workbench.HistoryAdded)
	release := n.b.fake.HoldHistory()
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := n.b.AppendHistory(context.Background(), c)
			done <- err
		}()
	}
	asking(t, n.b.fake, 2) // neither has added it
	release()
	first, second := <-done, <-done
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, workbench.ErrHistoryStale) {
		t.Errorf("errors = %v and %v", first, second)
	}
	if got := said(n.b.messages(t, x.ID)); got != "ask a||answer a|there|re: there" {
		t.Errorf("messages = %s", got)
	}
	checked(t, n.b, x.ID, workbench.HistoryCurrent)
}
