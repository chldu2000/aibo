package workbench_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// importBench is a workbench with one workspace, whose Agent echoes.
func importBench(t *testing.T) (*bench, model.Workspace) {
	t.Helper()
	b := open(t, t.TempDir(), echoes)
	t.Cleanup(func() { b.Close() })
	ws, err := b.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b, ws
}

// talk is the native session id: a question, a tool call and an answer.
func talk(id string, ws model.Workspace, more ...agent.HistoryItem) fake.HistoryRead {
	items := []agent.HistoryItem{historyUser("", "ask "+id), historyCall("t", "ls", `{}`), historyResult("t", "files"), historyReply("", "answer "+id)}
	return readSession(listedSession(id, ws.Path, 1), append(items, more...)...)
}

// offer makes these the native sessions that can be read.
func offer(b *bench, support agent.HistorySupport, reads ...fake.HistoryRead) {
	h := fake.History{Support: support, Reads: map[string]fake.HistoryRead{}}
	for _, r := range reads {
		h.Reads[r.Result.Session.ID] = r
	}
	b.fake.SetHistory(h)
}

// confirmed previews native sessions and confirms each.
func confirmed(t *testing.T, b *bench, ws model.Workspace, ids ...string) []workbench.HistoryPick {
	t.Helper()
	d := discover(t, b)
	d.choose(t, ws)
	var out []workbench.HistoryPick
	for _, id := range ids {
		got := d.look(t, id)
		if got.Result == nil {
			t.Fatalf("%s: preview = %+v", id, got)
		}
		p, err := got.Result.Confirm(true)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func outcomesAre(t *testing.T, got []workbench.HistoryImportResult, want ...workbench.HistoryImportOutcome) {
	t.Helper()
	var outcomes []workbench.HistoryImportOutcome
	for _, r := range got {
		outcomes = append(outcomes, r.Outcome)
	}
	if !slices.Equal(outcomes, want) {
		t.Fatalf("outcomes = %q, want %q: %+v", outcomes, want, got)
	}
}

// importOne previews, confirms and imports a native session.
func importOne(t *testing.T, b *bench, ws model.Workspace, id string) model.Session {
	t.Helper()
	got := b.ImportHistory(t.Context(), confirmed(t, b, ws, id), nil)
	outcomesAre(t, got, workbench.HistoryImported)
	x, ok := b.Session(got[0].SessionID)
	if !ok {
		t.Fatal("the imported session is not there")
	}
	return x
}

func TestImportHistoryMixedBatch(t *testing.T) {
	b, ws := importBench(t)
	ids := []string{"good", "damaged", "running", "changed", "gone", "same"}
	var all []fake.HistoryRead
	for _, id := range ids {
		all = append(all, talk(id, ws))
	}
	offer(b, allHistory, all...)
	picks := confirmed(t, b, ws, ids...)

	damaged, running, same := talk("damaged", ws), talk("running", ws), talk("same", ws)
	damaged.Err = agent.ErrHistoryUnreliable // after its batches came
	running.Result.Session.Activity = agent.HistoryRunning
	same.Result.Version = "v2" // of the same content
	offer(b, allHistory, all[0], damaged, running, talk("changed", ws, historyUser("", "and more")), same)

	var told []int
	got := b.ImportHistory(t.Context(), append(slices.Clone(picks), picks[0]), func(i int, r workbench.HistoryImportResult) {
		if r.Pick.NativeID != append(slices.Clone(ids), "good")[i] {
			t.Errorf("result %d is of %q", i, r.Pick.NativeID)
		}
		told = append(told, i)
	})
	outcomesAre(t, got, workbench.HistoryImported, workbench.HistoryFailed, workbench.HistoryFailed, workbench.HistoryOutdated,
		workbench.HistoryFailed, workbench.HistoryImported, workbench.HistoryExisting)
	for i, want := range []error{nil, agent.ErrHistoryUnreliable, workbench.ErrHistoryRunning, workbench.ErrHistoryStale, agent.ErrHistoryNotFound, nil, nil} {
		if !errors.Is(got[i].Err, want) {
			t.Errorf("result %d: err = %v, want %v", i, got[i].Err, want)
		}
	}
	if !slices.Equal(told, []int{0, 1, 2, 3, 4, 5, 6}) || got[6].SessionID != got[0].SessionID || len(b.Sessions()) != 2 {
		t.Errorf("told %v, %d sessions, results = %+v", told, len(b.Sessions()), got)
	}

	// Once the sources are as previewed again, trying again does.
	offer(b, allHistory, all...)
	outcomesAre(t, b.ImportHistory(t.Context(), picks[1:5], nil),
		workbench.HistoryImported, workbench.HistoryImported, workbench.HistoryImported, workbench.HistoryImported)
	for _, r := range b.ImportHistory(t.Context(), picks, nil) {
		if r.Outcome != workbench.HistoryExisting {
			t.Errorf("imported again: %+v", r)
		}
	}
	if len(b.Sessions()) != len(ids) || len(b.fake.Starts()) != 0 {
		t.Errorf("%d sessions, %d native sessions started", len(b.Sessions()), len(b.fake.Starts()))
	}
}

func TestImportHistoryCanceled(t *testing.T) {
	b, ws := importBench(t)
	offer(b, allHistory, talk("a", ws), talk("b", ws), talk("c", ws))
	picks := confirmed(t, b, ws, "a", "b", "c")

	// While one is read, none of it is left.
	release := b.fake.HoldHistory()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	outcomesAre(t, b.ImportHistory(ctx, picks, nil), workbench.HistoryNotTried, workbench.HistoryNotTried, workbench.HistoryNotTried)
	release()
	if len(b.Sessions()) != 0 || b.fake.OpenHistories() != 0 {
		t.Errorf("%d sessions, %d histories open", len(b.Sessions()), b.fake.OpenHistories())
	}

	// Between two, the first stays.
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	got := b.ImportHistory(ctx, picks, func(int, workbench.HistoryImportResult) { cancel() })
	outcomesAre(t, got, workbench.HistoryImported, workbench.HistoryNotTried, workbench.HistoryNotTried)
	if got[2].Pick.NativeID != "c" || len(b.Sessions()) != 1 {
		t.Errorf("results = %+v, %d sessions", got, len(b.Sessions()))
	}
	again := b.ImportHistory(t.Context(), picks, nil)
	outcomesAre(t, again, workbench.HistoryExisting, workbench.HistoryImported, workbench.HistoryImported)
	if again[0].SessionID != got[0].SessionID || len(b.Sessions()) != 3 {
		t.Errorf("results = %+v, %d sessions", again, len(b.Sessions()))
	}
}

func TestImportHistoryWorkbenchCloses(t *testing.T) {
	b, ws := importBench(t)
	offer(b, allHistory, talk("a", ws))
	picks := confirmed(t, b, ws, "a")
	release := b.fake.HoldHistory()
	defer release()
	done := make(chan []workbench.HistoryImportResult, 1)
	go func() { done <- b.ImportHistory(context.Background(), picks, nil) }()
	asking(t, b.fake, 1)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	outcomesAre(t, <-done, workbench.HistoryNotTried)
	outcomesAre(t, b.ImportHistory(t.Context(), picks, nil), workbench.HistoryNotTried)
}

// Two windows importing the same make one session of it.
func TestImportHistoryAtOnce(t *testing.T) {
	b, ws := importBench(t)
	offer(b, allHistory, talk("a", ws))
	picks := confirmed(t, b, ws, "a")
	release := b.fake.HoldHistory()
	done := make(chan workbench.HistoryImportResult, 2)
	for range 2 {
		go func() { done <- b.ImportHistory(context.Background(), picks, nil)[0] }()
	}
	asking(t, b.fake, 2) // neither found it managed
	release()
	x, y := <-done, <-done
	if y.Outcome == workbench.HistoryImported {
		x, y = y, x
	}
	if x.Outcome != workbench.HistoryImported || y.Outcome != workbench.HistoryExisting || x.SessionID != y.SessionID || len(b.Sessions()) != 1 {
		t.Errorf("results = %+v and %+v, %d sessions", x, y, len(b.Sessions()))
	}
}

// What the preview told of the workspace, the Agent and other sessions is
// checked again.
func TestImportHistoryChecksAgain(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*testing.T, *bench, model.Workspace)
		want   error
	}{
		"removed": {func(t *testing.T, b *bench, ws model.Workspace) { b.RemoveWorkspace(ws.ID) }, workbench.ErrNoSuchWorkspace},
		"moved":   {func(t *testing.T, b *bench, ws model.Workspace) { b.Relocate(ws.ID, t.TempDir()) }, agent.ErrHistoryWorkspace},
		"missing": {func(t *testing.T, b *bench, ws model.Workspace) {
			if err := os.RemoveAll(ws.Path); err != nil {
				t.Fatal(err)
			}
			b.CheckWorkspaces()
		}, workbench.ErrWorkspaceMissing},
		"no Agent": {func(t *testing.T, b *bench, ws model.Workspace) { b.UnregisterAgent(fake.Kind) }, workbench.ErrUnknownAgent},
	} {
		// Before it is read, and while it is.
		for _, during := range []bool{false, true} {
			b, ws := importBench(t)
			offer(b, allHistory, talk("a", ws))
			picks := confirmed(t, b, ws, "a")
			done := make(chan []workbench.HistoryImportResult, 1)
			run := func() { done <- b.ImportHistory(context.Background(), picks, nil) }
			if during {
				release := b.fake.HoldHistory()
				go run()
				asking(t, b.fake, 1)
				c.change(t, b, ws)
				release()
			} else {
				c.change(t, b, ws)
				run()
			}
			got := <-done
			if got[0].Outcome != workbench.HistoryFailed || !errors.Is(got[0].Err, c.want) || len(b.Sessions()) != 0 {
				t.Errorf("%s, during = %v: results = %+v, want %v", name, during, got, c.want)
			}
		}
	}
}

func TestImportHistorySuspected(t *testing.T) {
	b, ws := discoveryBench(t)
	offer(b, allHistory, talk("same", ws))
	picks := confirmed(t, b, ws, "same")
	// As if the twin had come after the preview.
	unshown := slices.Clone(picks)
	unshown[0].Suspected = nil
	got := b.ImportHistory(t.Context(), unshown, nil)
	outcomesAre(t, got, workbench.HistoryOutdated)
	if !errors.Is(got[0].Err, workbench.ErrHistorySuspected) {
		t.Errorf("err = %v", got[0].Err)
	}
	outcomesAre(t, b.ImportHistory(t.Context(), picks, nil), workbench.HistoryImported)
}

// The native session of a turn just begun may be on disk before the Agent
// told its ID.
func TestImportHistoryOfOwnTurn(t *testing.T) {
	b, ws := importBench(t)
	old := talk("old", ws)
	old.Result.Session.CreatedAt = time.Now().Add(-time.Hour)
	offer(b, allHistory, talk("new", ws), old)
	picks := confirmed(t, b, ws, "new", "old")
	s, err := b.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	release := b.fake.HoldStarts()
	defer release()
	if err := b.SendMessageAsync(s.ID, workbench.Outgoing{Text: "hi"}, nil); err != nil {
		t.Fatal(err)
	}
	got := b.ImportHistory(t.Context(), picks, nil)
	outcomesAre(t, got, workbench.HistoryFailed, workbench.HistoryImported)
	if !errors.Is(got[0].Err, workbench.ErrHistoryRunning) {
		t.Errorf("err = %v", got[0].Err)
	}
	release()
	b.idle(t, s.ID)
	outcomesAre(t, b.ImportHistory(t.Context(), picks[:1], nil), workbench.HistoryImported)
}

// An imported session is read and referenced without its source, and its first
// message resumes the native session with the workbench's settings.
func TestImportedSessionContinues(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, echoes)
	settings := b.Settings()
	settings.DefaultModes = map[agent.Kind]string{fake.Kind: fake.ModeEdits}
	if err := b.SetSettings(settings); err != nil {
		t.Fatal(err)
	}
	ws, err := b.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer(b, allHistory, talk("a", ws))
	x := importOne(t, b, ws, "a")
	if x.Title != "about a" || x.TitleManual || x.ReadOnly || x.Mode != fake.ModeEdits || len(x.Rules) != 0 || len(x.ReadDirs) != 0 ||
		!slices.Equal(x.NativeIDs, []string{"a"}) || !x.ActiveAt.Equal(discoveryNow.Add(time.Minute)) {
		t.Errorf("session = %+v", x)
	}
	// The question was never aibo's to send again.
	if err := b.Retry(x.ID); !errors.Is(err, workbench.ErrNothingToRetry) {
		t.Errorf("Retry = %v", err)
	}
	if n := len(b.fake.Starts()); n != 0 {
		t.Errorf("importing started %d native sessions", n)
	}
	b.Close()

	const history = "ask a||answer a"
	b = open(t, dir, echoes) // offering no history
	got, _ := b.Session(x.ID)
	if im := got.Import; im == nil || im.NativeID != "a" || im.Title != "about a" || im.Source.Agent != fake.Kind {
		t.Errorf("import = %+v", got.Import)
	}
	ms := b.messages(t, x.ID)
	if said(ms) != history || ms[1].Tool == nil || ms[1].Tool.Output != "files" {
		t.Errorf("messages = %+v", ms)
	}
	target, err := b.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := b.ReferenceRange(x.ID, 1, 2, target.ID); err != nil || r.Count != 2 {
		t.Errorf("reference = %+v, %v", r, err)
	}
	offer(b, allHistory, talk("a", ws)) // looked at before it is resumed
	b.fake.FailResumes("lost")
	if err := b.Send(x.ID, "go on"); !errors.Is(err, agent.ErrResumeFailed) {
		t.Errorf("Send = %v", err)
	}
	if err := b.Send(x.ID, "go on"); !errors.Is(err, workbench.ErrNeedsRecovery) {
		t.Errorf("Send = %v", err)
	}
	got, _ = b.Session(x.ID)
	if starts := b.fake.Starts(); len(starts) != 1 || !slices.Equal(got.NativeIDs, []string{"a"}) || said(b.messages(t, x.ID)) != history {
		t.Errorf("starts = %+v, session = %+v", starts, got)
	}
	b.Close()

	b = open(t, dir, echoes)
	defer b.Close()
	offer(b, allHistory, talk("a", ws))
	b.say(t, x.ID, "go on")
	starts := b.fake.Starts()
	if len(starts) != 1 || starts[0].ResumeID != "a" || starts[0].Mode != fake.ModeEdits || starts[0].ReadOnly || len(starts[0].Rules) != 0 || len(starts[0].ReadDirs) != 0 {
		t.Errorf("starts = %+v", starts)
	}
	got, _ = b.Session(x.ID)
	if !slices.Equal(got.NativeIDs, []string{"a"}) || said(b.messages(t, x.ID)) != history+"|go on|re: go on" {
		t.Errorf("session = %+v, messages %s", got, said(b.messages(t, x.ID)))
	}
}

// What an import brought, and what it lacks, is told after a restart too.
func TestImportNotes(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, echoes)
	ws, err := b.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer(b, allHistory, talk("a", ws, agent.HistoryItem{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapUnavailable}},
		agent.HistoryItem{Kind: agent.HistoryUser, Attachments: []agent.HistoryAttachment{{Name: "shot.png"}}}))
	x := importOne(t, b, ws, "a")
	b.Close()

	b = open(t, dir, echoes)
	defer b.Close()
	notes, err := b.ImportNotes(x.ID)
	if err != nil || len(notes.Spans) != 1 || notes.Spans[0].From != 1 || notes.Spans[0].To != 4 ||
		len(notes.Gaps) != 1 || notes.Gaps[0].AfterSeq != 3 || notes.Gaps[0].Kind != agent.HistoryGapUnavailable {
		t.Errorf("notes = %+v, %v", notes, err)
	}
	ms := b.messages(t, x.ID)
	if as := ms[len(ms)-1].Attachments; len(as) != 1 || !workbench.AttachmentUnavailable(as[0]) {
		t.Errorf("attachments = %+v", as)
	}
	own, err := b.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	if notes, err := b.ImportNotes(own.ID); err != nil || len(notes.Spans)+len(notes.Gaps) != 0 {
		t.Errorf("notes of a session not imported = %+v, %v", notes, err)
	}
	if _, err := b.ImportNotes("nobody"); !errors.Is(err, workbench.ErrNoSuchSession) {
		t.Errorf("err = %v", err)
	}
}

// refusesAll checks that nothing gets the session's Agent to act.
func refusesAll(t *testing.T, b *bench, id string) {
	t.Helper()
	words := workbench.Outgoing{Text: "hi"}
	for name, err := range map[string]error{
		"send":    b.Send(id, "hi"),
		"command": b.SendMessage(id, workbench.Outgoing{Command: "clear"}),
		"later":   b.SendMessageAsync(id, words, nil),
		"queue":   b.QueueMessage(id, words),
		"steer":   b.SteerMessage(id, words),
		"compact": b.Compact(id),
		"retry":   b.Retry(id),
	} {
		if !errors.Is(err, workbench.ErrImportedReadOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, err := range map[string]error{"goal": b.SetGoal(id, "all of it"), "mode": b.SetMode(id, fake.ModeAuto)} {
		if !errors.Is(err, workbench.ErrReadOnlySession) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(b.fake.Starts()) != 0 || len(b.Queue(id).Items) != 0 || len(b.Outbox(id).Pending) != 0 {
		t.Error("something was sent, or waits to be")
	}
}

func TestImportedReadOnlySendsNothing(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, echoes)
	b.fake.Branch(true) // a side conversation could be held to reading
	ws, err := b.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer(b, agent.HistorySupport{Read: true}, talk("a", ws))
	x := importOne(t, b, ws, "a")
	if !x.ReadOnly || x.Temporary {
		t.Fatalf("session = %+v", x)
	}
	refusesAll(t, b, x.ID)
	b.Close()

	b = open(t, dir, echoes)
	defer b.Close()
	b.fake.Branch(true)
	refusesAll(t, b, x.ID)
	target, err := b.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReferenceSession(x.ID, target.ID); err != nil {
		t.Error(err)
	}
	if said(b.messages(t, x.ID)) != "ask a||answer a" {
		t.Errorf("messages = %s", said(b.messages(t, x.ID)))
	}
}

// A snapshot is beside the session that has the native session, and takes
// nothing from it.
func TestImportHistorySnapshot(t *testing.T) {
	b, ws := importBench(t)
	offer(b, allHistory, talk("a", ws))
	picks := confirmed(t, b, ws, "a")
	x := importOne(t, b, ws, "a")
	copied, err := workbench.SnapshotHistory(t.Context(), b.Workbench, picks[0])
	if err != nil {
		t.Fatal(err)
	}
	if !copied.ReadOnly || copied.NativeID() != "" || copied.Import.NativeID != "a" || said(b.messages(t, copied.ID)) != "ask a||answer a" {
		t.Errorf("snapshot = %+v", copied)
	}
	refusesAll(t, b, copied.ID)
	if got := b.ImportHistory(t.Context(), picks, nil); got[0].Outcome != workbench.HistoryExisting || got[0].SessionID != x.ID {
		t.Errorf("results = %+v", got)
	}
}
