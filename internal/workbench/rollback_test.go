package workbench_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// kept stands in for the checkpoints an Agent keeps: the one file of the
// workspace as it was at each.
type kept struct {
	path string

	mu       sync.Mutex
	at       map[string]string
	fail     error // of restoring
	halfway  bool  // restoring does nothing, and says it did
	previews int
	restored []string
}

func (k *kept) rewind(checkpoint string, dry bool) (agent.FileRewind, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	was, ok := k.at[checkpoint]
	if !ok {
		return agent.FileRewind{}, agent.Undelivered(agent.ErrNoCheckpoint)
	}
	var r agent.FileRewind
	if now, _ := os.ReadFile(k.path); string(now) != was {
		r = agent.FileRewind{Files: []string{k.path}, Insertions: 1, Deletions: 1}
	}
	if dry {
		k.previews++
		return r, nil
	}
	k.restored = append(k.restored, checkpoint)
	if k.fail != nil {
		return agent.FileRewind{}, k.fail
	}
	if k.halfway {
		return r, nil
	}
	return r, os.WriteFile(k.path, []byte(was), 0o644)
}

func (k *kept) write(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(k.path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (k *kept) read() string {
	b, _ := os.ReadFile(k.path)
	return string(b)
}

// keeping has the bench's fake Agent keep checkpoints of a file of the
// workspace.
func (b *bench) keeping(ws model.Workspace) *kept {
	k := &kept{path: filepath.Join(ws.Path, "notes.txt"), at: map[string]string{}}
	b.fake.RewindWith(k.rewind)
	return k
}

func (b *bench) preview(t *testing.T, id string, seq int) workbench.RollbackPreview {
	t.Helper()
	p, err := b.PreviewRollback(id, seq)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (b *bench) goBack(t *testing.T, id string, seq int, c workbench.RollbackChoice) workbench.RollbackResult {
	t.Helper()
	r, err := b.RollBack(id, b.preview(t, id, seq), c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var (
	justContext = workbench.RollbackChoice{Context: true}
	justFiles   = workbench.RollbackChoice{Files: true}
	both        = workbench.RollbackChoice{Context: true, Files: true}
)

// Where the Agent cannot go back itself, the session goes on in a fork from
// exactly the turn before; its messages stay, and references read them.
func TestRollBackByFork(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	for _, w := range []string{"one", "two", "three"} {
		b.say(t, s.ID, w)
	}
	other, _ := b.NewSession(s.WorkspaceID, s.Agent, "")
	ref, err := b.ReferenceRange(s.ID, 3, 4, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.say(t, other.ID, "look")
	reads := b.fake.Starts()[1]
	before, _ := b.Session(s.ID)

	p := b.preview(t, s.ID, 3)
	if p.Context != nil || p.Blocked != nil || p.Files != nil || p.FilesErr != nil || len(p.Turns) != 2 ||
		p.Turns[0] != (workbench.RolledTurn{Seq: 3, Text: "two", Messages: 2}) || p.Turns[1].Text != "three" {
		t.Fatalf("preview = %+v", p)
	}
	r, err := b.RollBack(s.ID, p, justContext)
	if err != nil || r.Context != workbench.RollbackDone || r.Files != workbench.RollbackNotAsked || !r.Whole() {
		t.Fatalf("result = %+v, %v", r, err)
	}
	if got := said(b.messages(t, s.ID)); got != "one|re: one|two|re: two|three|re: three" {
		t.Errorf("messages = %s", got)
	}
	ms := b.Markers(s.ID)
	if len(ms) != 1 || ms[0].Kind != model.RolledBack || ms[0].From != 3 || ms[0].AfterSeq != 6 {
		t.Errorf("markers = %+v", ms)
	}
	starts := b.fake.Starts()
	if f := starts[len(starts)-1]; f.ResumeID != "" || f.Fork == nil || *f.Fork != (agent.ForkPoint{NativeID: before.NativeID(), Boundary: "end-1"}) {
		t.Errorf("started %+v, fork %+v", f, f.Fork)
	}
	if text, failed := call(t, reads, "read_reference", map[string]any{"ref_id": ref.ID}); failed || !strings.Contains(text, "re: two") {
		t.Errorf("the reference reads %q", text)
	}

	// What left the context is no place to fork from, go back to or repeat.
	br, _ := b.Branches(s.ID)
	if !errors.Is(br.Fork[4], workbench.ErrRolledBack) || !errors.Is(br.Edit[3], workbench.ErrRolledBack) || !errors.Is(br.Back[5], workbench.ErrRolledBack) || br.Fork[2] != nil {
		t.Errorf("branches = %+v", br)
	}
	if err := b.Retry(s.ID); !errors.Is(err, workbench.ErrNothingToRetry) {
		t.Errorf("Retry = %v", err)
	}
	if _, err := b.PreviewRollback(s.ID, 3); !errors.Is(err, workbench.ErrRolledBack) {
		t.Errorf("again: %v", err)
	}

	// The session goes on from there, also once aibo started again, and goes
	// back once more over what is left.
	b.say(t, s.ID, "four")
	b.Close()
	b = branching(t, dir)
	b.say(t, s.ID, "five")
	now, _ := b.Session(s.ID)
	if now.NativeID() == before.NativeID() || now.ForkPoint() != nil || b.fake.Starts()[0].ResumeID != now.NativeID() {
		t.Errorf("native sessions = %v", now.NativeIDs)
	}
	p = b.preview(t, s.ID, 7)
	if len(p.Turns) != 2 || p.Context != nil {
		t.Fatalf("preview = %+v", p)
	}
	if r := b.goBack(t, s.ID, 7, justContext); !r.Whole() {
		t.Errorf("result = %+v", r)
	}
	starts = b.fake.Starts()
	if f := starts[len(starts)-1].Fork; f == nil || *f != (agent.ForkPoint{NativeID: before.NativeID(), Boundary: "end-1"}) {
		t.Errorf("the second fork is from %+v", f)
	}
	x, _, err := b.EditResend(s.ID, 1, "")
	if err != nil || len(b.messages(t, x.ID)) != 0 {
		t.Errorf("a fork from before all: %v", err)
	}
}

// The fork is made at once, and made again when aibo ended before a message
// was sent in it.
func TestRollBackSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	b.say(t, s.ID, "two")
	// The fake names its native session at once; an Agent like Claude Code
	// does with its first turn. Either way the next start goes on from there.
	b.goBack(t, s.ID, 3, justContext)
	b.goBack(t, s.ID, 1, justContext)
	b.Close()
	b = branching(t, dir)
	b.say(t, s.ID, "uno")
	if f := b.fake.Starts()[0]; f.Fork != nil || f.ResumeID != "" {
		t.Errorf("not an empty context: %+v", f)
	}
	if ms := b.Markers(s.ID); len(ms) != 2 || ms[1].From != 1 || ms[1].AfterSeq != 4 {
		t.Errorf("markers = %+v", ms)
	}
	if br, _ := b.Branches(s.ID); br.Edit[5] != nil || br.Fork[6] != nil {
		t.Errorf("after going back over everything: %+v", br)
	}
}

// An Agent that goes back in place keeps its native session; when it does
// not, or does not say, the fork makes sure.
func TestRollBackInPlace(t *testing.T) {
	for name, c := range map[string]struct {
		err         error
		forks       bool
		forkFails   bool
		want        workbench.RollbackOutcome
		wantMarkers int
	}{
		"reverted":             {nil, false, false, workbench.RollbackDone, 1},
		"refused, so forked":   {agent.Undelivered(errors.New("no")), true, false, workbench.RollbackDone, 1},
		"not told, so forked":  {errors.New("timeout"), true, false, workbench.RollbackDone, 1},
		"neither":              {agent.Undelivered(errors.New("no")), true, true, workbench.RollbackFailed, 0},
		"not told, nor forked": {errors.New("timeout"), true, true, workbench.RollbackUnknown, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := branching(t, t.TempDir())
			var points []agent.RevertPoint
			b.fake.RevertWith(func(p agent.RevertPoint) error {
				points = append(points, p)
				return c.err
			})
			_, s := newSession(t, b)
			b.say(t, s.ID, "one")
			b.say(t, s.ID, "two")
			before, _ := b.Session(s.ID)
			p := b.preview(t, s.ID, 3)
			if c.forkFails {
				b.fake.FailResumes("gone")
			}
			r, err := b.RollBack(s.ID, p, justContext)
			if err != nil || r.Context != c.want || (r.ContextErr != nil) != c.forkFails {
				t.Fatalf("result = %+v, %v", r, err)
			}
			if len(points) != 1 || points[0] != (agent.RevertPoint{Before: "end-2", Keep: "end-1"}) {
				t.Errorf("reverted to %+v", points)
			}
			now, _ := b.Session(s.ID)
			if n := len(b.fake.Starts()); (n > 1) != c.forks {
				t.Errorf("%d starts", n)
			}
			if (c.want != workbench.RollbackDone || !c.forks) && now.NativeID() != before.NativeID() {
				t.Errorf("native sessions = %v", now.NativeIDs)
			}
			if ms := b.Markers(s.ID); len(ms) != c.wantMarkers {
				t.Errorf("markers = %+v", ms)
			}
			b.fake.FailResumes("")
			if c.forkFails {
				// What is queued next waits for the user.
				if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "next"}); err != nil {
					t.Fatal(err)
				}
				if q := b.Queue(s.ID); q.Paused != workbench.PausedRollback || len(q.Items) != 1 {
					t.Errorf("queue = %+v", q)
				}
				return
			}
			b.say(t, s.ID, "three")
		})
	}
}

// The files go back to the Agent's checkpoint, apart from the context or
// before it.
func TestRestoreFiles(t *testing.T) {
	b := branching(t, t.TempDir())
	ws, s := newSession(t, b)
	k := b.keeping(ws)
	k.at["cp-1"], k.at["cp-2"] = "", "first"
	b.say(t, s.ID, "one")
	b.say(t, s.ID, "two")
	k.write(t, "second")

	p := b.preview(t, s.ID, 3)
	if p.Files == nil || len(p.Files.Files) != 1 || p.Files.Files[0] != (workbench.RestoredFile{Path: "notes.txt", Later: true}) || p.Files.Insertions != 1 {
		t.Fatalf("files = %+v, %v", p.Files, p.FilesErr)
	}
	if k.read() != "second" || len(k.restored) != 0 {
		t.Fatal("the preview changed files")
	}
	r, err := b.RollBack(s.ID, p, justFiles)
	if err != nil || r.Files != workbench.RollbackDone || r.Restored != 1 || r.Context != workbench.RollbackNotAsked {
		t.Fatalf("result = %+v, %v", r, err)
	}
	if k.read() != "first" {
		t.Errorf("the file holds %q", k.read())
	}
	if ms := b.Markers(s.ID); len(ms) != 1 || ms[0].Kind != model.FilesRestored || ms[0].From != 3 || ms[0].Files != 1 {
		t.Errorf("markers = %+v", ms)
	}
	if n := len(b.fake.Starts()); n != 1 {
		t.Errorf("%d starts: the context did not stay", n)
	}

	k.write(t, "third")
	if r := b.goBack(t, s.ID, 3, both); r.Files != workbench.RollbackDone || r.Context != workbench.RollbackDone || k.read() != "first" {
		t.Errorf("both: %+v, the file holds %q", r, k.read())
	}
	// The fork has not the checkpoints of the native session before it.
	if p := b.preview(t, s.ID, 1); p.Files != nil || p.FilesErr != nil || p.Context != nil {
		t.Errorf("after the fork: %+v", p)
	}
}

// A file the turn itself changed last is not said to have changed later.
func TestLaterChangesAreTold(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	b.fake.Branch(true)
	ws, s := newSession(t, b)
	k := b.keeping(ws)
	k.at["cp-1"] = ""
	if err := b.Send(s.ID, "one"); err != nil {
		t.Fatal(err)
	}
	k.write(t, "agent's")
	sc.emit(agent.ToolStarted{ToolID: "w", Name: "Write"},
		agent.ToolFinished{ToolID: "w", Changes: []agent.FileChange{{Path: "notes.txt", Kind: agent.FileAdded}}})
	sc.endTurn()
	b.idle(t, s.ID)
	if p := b.preview(t, s.ID, 1); p.Files == nil || p.Files.Files[0].Later {
		t.Fatalf("files = %+v, %v", p.Files, p.FilesErr)
	}
	k.write(t, "the user's")
	later := b.messages(t, s.ID)[1].FinishedAt.Add(10e9)
	if err := os.Chtimes(k.path, later, later); err != nil {
		t.Fatal(err)
	}
	if p := b.preview(t, s.ID, 1); !p.Files.Files[0].Later {
		t.Error("a later change is not told")
	}
}

// Nothing is done on a preview that no longer holds.
func TestStalePreview(t *testing.T) {
	b := branching(t, t.TempDir())
	ws, s := newSession(t, b)
	k := b.keeping(ws)
	k.at["cp-1"] = ""
	b.say(t, s.ID, "one")
	k.write(t, "seen")

	p := b.preview(t, s.ID, 1)
	k.write(t, "SEEN") // as long as before
	if _, err := b.RollBack(s.ID, p, both); !errors.Is(err, workbench.ErrPreviewStale) {
		t.Errorf("a file changed: %v", err)
	}
	if k.read() != "SEEN" || len(k.restored) != 0 || len(b.Markers(s.ID)) != 0 || b.Status(s.ID).Running {
		t.Error("something was done")
	}
	// The context alone does not depend on the files, but on the messages.
	b.say(t, s.ID, "two")
	if _, err := b.RollBack(s.ID, p, justContext); !errors.Is(err, workbench.ErrPreviewStale) {
		t.Errorf("a turn more: %v", err)
	}
	if len(b.Markers(s.ID)) != 0 {
		t.Error("something was done")
	}
}

// When the files are not restored, or that is not known, the context stays
// and nothing goes on by itself.
func TestFilesNotRestored(t *testing.T) {
	for name, c := range map[string]struct {
		fail    error
		halfway bool
		want    workbench.RollbackOutcome
		markers int
	}{
		"refused":   {agent.Undelivered(errors.New("no")), false, workbench.RollbackFailed, 0},
		"not known": {errors.New("timeout"), false, workbench.RollbackUnknown, 1},
		"in part":   {nil, true, workbench.RollbackPartial, 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := branching(t, t.TempDir())
			ws, s := newSession(t, b)
			k := b.keeping(ws)
			k.at["cp-1"], k.fail, k.halfway = "", c.fail, c.halfway
			b.say(t, s.ID, "one")
			k.write(t, "text")
			r := b.goBack(t, s.ID, 1, both)
			if r.Files != c.want || r.Context != workbench.RollbackSkipped || r.Whole() || (r.FilesErr != nil) != (c.fail != nil) {
				t.Errorf("result = %+v", r)
			}
			if c.halfway && !slices.Equal(r.Left, []string{"notes.txt"}) {
				t.Errorf("left = %v", r.Left)
			}
			ms := b.Markers(s.ID)
			if len(ms) != c.markers || c.markers > 0 && (ms[0].Kind != model.FilesRestored || ms[0].Files != 0 || ms[0].Stopped != (c.fail != nil)) {
				t.Errorf("markers = %+v", ms)
			}
			b.QueueMessage(s.ID, workbench.Outgoing{Text: "next"})
			if q := b.Queue(s.ID); q.Paused != workbench.PausedRollback {
				t.Errorf("queue = %+v", q)
			}
		})
	}
}

// The files restored and the context not are told apart.
func TestContextFailsAfterTheFiles(t *testing.T) {
	b := branching(t, t.TempDir())
	ws, s := newSession(t, b)
	k := b.keeping(ws)
	k.at["cp-2"] = "first"
	b.say(t, s.ID, "one")
	b.say(t, s.ID, "two")
	k.write(t, "second")
	p := b.preview(t, s.ID, 3)
	b.fake.FailResumes("gone")
	r, err := b.RollBack(s.ID, p, both)
	if err != nil || r.Files != workbench.RollbackDone || r.Context != workbench.RollbackFailed || !errors.Is(r.ContextErr, agent.ErrResumeFailed) {
		t.Fatalf("result = %+v, %v", r, err)
	}
	if ms := b.Markers(s.ID); len(ms) != 1 || ms[0].Kind != model.FilesRestored {
		t.Errorf("markers = %+v", ms)
	}
	// The session goes on in its context, as it was.
	b.fake.FailResumes("")
	before, _ := b.Session(s.ID)
	b.say(t, s.ID, "three")
	starts := b.fake.Starts()
	if f := starts[len(starts)-1]; f.ResumeID != before.NativeID() || before.NativeID() == "" {
		t.Errorf("started %+v", f)
	}
}

// Without a checkpoint only the context goes back; without the turn's end
// known, only the files.
func TestContextAndFilesApart(t *testing.T) {
	b := branching(t, t.TempDir())
	ws, s := newSession(t, b)
	k := b.keeping(ws)
	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndLimited})
	b.say(t, s.ID, "one")
	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndCompleted})
	b.say(t, s.ID, "two")
	k.at["cp-2"] = "x"
	p := b.preview(t, s.ID, 3)
	if !errors.Is(p.Context, workbench.ErrNoForkPoint) || p.Files == nil {
		t.Errorf("preview = %+v", p)
	}
	if _, err := b.RollBack(s.ID, p, both); !errors.Is(err, workbench.ErrNoForkPoint) || len(k.restored) != 0 {
		t.Errorf("RollBack = %v", err)
	}
	if br, _ := b.Branches(s.ID); br.Back[3] != nil || br.Edit[3] == nil {
		t.Errorf("branches = %+v", br)
	}
	if p := b.preview(t, s.ID, 1); p.Context != nil || p.Files != nil || p.FilesErr != nil {
		t.Errorf("without a checkpoint: %+v", p)
	}
}

// A session goes back only when nothing runs or waits, and nothing begins
// while it does.
func TestRollBackWhileBusy(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	b.fake.Branch(true)
	_, s := newSession(t, b)
	b.Send(s.ID, "one")
	sc.endTurn()
	b.idle(t, s.ID)
	idle := b.preview(t, s.ID, 1)
	b.Send(s.ID, "two")
	if p := b.preview(t, s.ID, 1); !errors.Is(p.Blocked, workbench.ErrTurnRunning) {
		t.Errorf("while a turn runs: %v", p.Blocked)
	}
	if _, err := b.RollBack(s.ID, idle, justContext); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("RollBack = %v", err)
	}
	b.QueueMessage(s.ID, workbench.Outgoing{Text: "three"})
	b.Stop(s.ID)
	b.idle(t, s.ID)
	if p := b.preview(t, s.ID, 1); !errors.Is(p.Blocked, workbench.ErrQueueReset) {
		t.Errorf("with a message queued: %v", p.Blocked)
	}
	if err := b.ClearQueue(s.ID, b.Queue(s.ID).Revision); err != nil {
		t.Fatal(err)
	}

	p := b.preview(t, s.ID, 2) // the first turn said nothing
	release := b.fake.HoldStarts()
	done := make(chan workbench.RollbackResult)
	go func() {
		r, _ := b.RollBack(s.ID, p, justContext)
		done <- r
	}()
	b.waitFor(t, "the session to go back", func() bool { return b.Status(s.ID).RollingBack })
	if err := b.Send(s.ID, "x"); !errors.Is(err, workbench.ErrRollingBack) {
		t.Errorf("Send = %v", err)
	}
	if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "x"}); !errors.Is(err, workbench.ErrRollingBack) {
		t.Errorf("QueueMessage = %v", err)
	}
	if err := b.Compact(s.ID); !errors.Is(err, workbench.ErrTurnRunning) {
		t.Errorf("Compact = %v", err)
	}
	if _, err := b.RollBack(s.ID, p, justContext); !errors.Is(err, workbench.ErrRollingBack) {
		t.Errorf("twice: %v", err)
	}
	release()
	if r := <-done; !r.Whole() || b.Status(s.ID).Running {
		t.Errorf("result = %+v", r)
	}
}
