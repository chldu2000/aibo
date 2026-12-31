package shell_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

const fakeName = "假 Agent"

var (
	importNow = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	// wholeHistory is an Agent that offers everything of its history.
	wholeHistory = agent.HistorySupport{List: true, Archived: true, Read: true, Resume: true}
)

// importWindow is a window on a workspace without sessions, whose Agents
// have native sessions of their own.
type importWindow struct {
	*slowStart
	sh    *shell.Shell
	ws    model.Workspace
	other *fake.Agent // the second Agent's
}

func newImportWindow(t *testing.T) *importWindow {
	t.Helper()
	f, other := fake.New(nil), fake.New(nil)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{f, second{other}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, err := wb.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sh := shell.New(wb, shell.Options{})
	x := &importWindow{slowStart: &slowStart{t: t, f: f, wb: wb, release: func() {}}, sh: sh, ws: ws, other: other}
	x.tt = ui.NewTester(sh.View, 1500, 1400)
	x.frame()
	return x
}

// native is the native session id, called "about id": a question, a tool call
// and an answer, then more.
func (x *importWindow) native(id string, more ...agent.HistoryItem) fake.HistoryRead {
	items := []agent.HistoryItem{
		{Kind: agent.HistoryUser, Text: "ask " + id},
		{Kind: agent.HistoryToolCall, Call: &agent.HistoryCall{ToolID: "t", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}},
		{Kind: agent.HistoryToolResult, Result: &agent.HistoryOutcome{ToolID: "t", Output: "files"}},
		{Kind: agent.HistoryReply, Text: "answer " + id},
	}
	return fake.HistoryRead{
		Batches: [][]agent.HistoryItem{append(items, more...)},
		Result: agent.HistoryResult{Version: "v1", Session: agent.HistorySession{ID: id, Title: "about " + id, Workspace: x.ws.Path,
			Source: agent.HistorySource{Agent: fake.Kind, Client: "cli"}, ActiveAt: importNow}},
	}
}

// history lists the native sessions on a page, and has them read.
func history(support agent.HistorySupport, reads ...fake.HistoryRead) fake.History {
	h := fake.History{Support: support, Pages: []fake.HistoryPage{{}}, Reads: map[string]fake.HistoryRead{}}
	for _, r := range reads {
		h.Pages[0].Sessions = append(h.Pages[0].Sessions, r.Result.Session)
		h.Reads[r.Result.Session.ID] = r
	}
	return h
}

func about(id string) string { return "about " + id }

// from opens the dialog from the workspace's menu, and chooses an Agent.
func (x *importWindow) from(agentName string) {
	x.t.Helper()
	if err := x.tt.RightClick(locales.FoldWorkspace(filepath.Base(x.ws.Path))); err != nil {
		x.t.Fatal(err)
	}
	if err := x.tt.ChooseMenuItem(locales.ImportSessions()); err != nil {
		x.t.Fatalf("%v; the menu is %q", err, x.tt.Menu())
	}
	x.frame()
	x.click(locales.ImportFrom(agentName))
}

// untilText waits until the window shows a text, or a part of one.
func (x *importWindow) untilText(part string) {
	x.t.Helper()
	x.until(fmt.Sprintf("%q", part), func() bool { return hasTextLike(x.tt, part) })
}

// review chooses native sessions of the list and previews them, until as many
// as ready can be imported.
func (x *importWindow) review(ready int, ids ...string) {
	x.t.Helper()
	for _, id := range ids {
		pick := locales.ImportPick(about(id), id)
		x.until(pick, func() bool { return x.tt.HasText(pick) })
		x.click(pick)
	}
	x.click(locales.ImportPreview(len(ids)))
	x.untilReady(ready)
}

// untilReady waits until every preview is read, and n can be imported.
func (x *importWindow) untilReady(n int) {
	x.t.Helper()
	x.until("the previews", func() bool {
		return exactly(x.tt, locales.ImportStart(n)) && !hasTextLike(x.tt, locales.ImportReading()) && !exactly(x.tt, locales.ImportWaiting())
	})
}

func (x *importWindow) lacksText(parts ...string) {
	x.t.Helper()
	for _, p := range parts {
		if hasTextLike(x.tt, p) {
			x.t.Errorf("the window shows %q: %q", p, x.tt.Texts())
		}
	}
}

// dialogOpen reports whether any page of the dialog shows.
func (x *importWindow) dialogOpen() bool {
	for _, title := range []string{locales.ImportExplain(), locales.ImportReviewTitle(), locales.ImportResults()} {
		if exactly(x.tt, title) {
			return true
		}
	}
	return false
}

// uniqueLabels fails if two controls have the same label.
func (x *importWindow) uniqueLabels(step string) {
	x.t.Helper()
	seen := map[string]bool{}
	for _, a := range x.tt.AccessAll() {
		switch a.Role {
		case ui.RoleGroup, ui.RoleButton, ui.RoleTextField, ui.RoleSwitch, ui.RoleTab, ui.RolePopUpButton:
			if a.Name != "" && seen[a.Name] {
				x.t.Errorf("%s: two controls are labelled %q", step, a.Name)
			}
			seen[a.Name] = true
		}
	}
}

// One session imported alone opens, with where it came from and what it lacks,
// and nothing is sent. The same in both languages.
func TestImportOneSession(t *testing.T) {
	for _, tag := range []string{"zh-Hans", "en"} {
		t.Run(tag, func(t *testing.T) {
			inLocale(t, tag)
			x := newImportWindow(t)
			x.f.SetHistory(history(wholeHistory,
				x.native("a",
					agent.HistoryItem{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapUnknown, Native: "odd"}},
					agent.HistoryItem{Kind: agent.HistoryUser, Text: "and this", Attachments: []agent.HistoryAttachment{{Name: "shot.png", MIME: "image/png"}}}),
				x.native("b")))

			if err := x.tt.RightClick(locales.FoldWorkspace(filepath.Base(x.ws.Path))); err != nil {
				t.Fatal(err)
			}
			menu := x.tt.Menu()
			if at := slices.Index(menu, locales.NewSession()); at < 0 || at+1 >= len(menu) || menu[at+1] != locales.ImportSessions() {
				t.Errorf("importing is not next to a new session: %q", menu)
			}
			if err := x.tt.ChooseMenuItem(locales.ImportSessions()); err != nil {
				t.Fatal(err)
			}
			x.frame()
			x.shows(locales.ImportExplain())
			if n := len(x.f.HistoryLists()); n != 0 {
				t.Errorf("asked %d times before an Agent was chosen", n)
			}
			x.click(locales.ImportFrom(fakeName))
			x.until("the list", func() bool { return x.tt.HasText(locales.ImportPick(about("a"), "a")) })
			x.uniqueLabels("the list")

			x.review(1, "a")
			gap := locales.ImportGapAfter("3", locales.ImportGapUnknown("odd"))
			x.shows(locales.ImportMessages(4), locales.ImportResumable(), gap, locales.ImportPrivacy(), locales.ImportNative())
			x.uniqueLabels("the preview")
			if len(x.wb.Sessions()) != 0 {
				t.Error("previewing stored a session")
			}
			x.click(locales.ImportEndsLabel(about("a"), "a"))
			x.shows("ask a", "answer a", locales.AttachmentMissing("shot.png"))

			x.click(locales.ImportStart(1))
			x.until("the session", func() bool { return !x.dialogOpen() && len(x.wb.Sessions()) == 1 })
			x.frame()
			s := x.wb.Sessions()[0]
			x.shows("answer a", "and this", gap, locales.ImportedBoundary(fakeName, s.Import.At.Local().Format("2006-01-02 15:04")),
				locales.AttachmentMissing("shot.png"))
			if !x.tt.Focused(locales.MessageAgent(fakeName)) {
				t.Error("the composer does not have the focus")
			}
			if n := len(x.f.Starts()); n != 0 {
				t.Errorf("importing started %d native sessions", n)
			}

			x.click(locales.SessionDetails())
			x.shows(locales.DetailImportSource(), fakeName+" · cli", locales.DetailImportAt(), locales.DetailImportTitle(), locales.DetailImportGaps())
		})
	}
}

// What cannot be offered says why, and what can be done.
func TestImportSources(t *testing.T) {
	broken := history(wholeHistory)
	broken.Pages[0].Err = agent.ErrHistoryInterrupted
	for _, c := range []struct {
		name   string
		script fake.History
		want   []string
		byID   bool
	}{
		{"empty", history(wholeHistory), []string{locales.ImportEmpty()}, true},
		{"by ID only", fake.History{Support: agent.HistorySupport{Read: true}}, []string{locales.ImportNoList()}, true},
		{"nothing", fake.History{}, []string{locales.ErrHistoryUnsupported(), locales.ImportTryAgain()}, false},
		{"unsafe", fake.History{Support: agent.HistorySupport{List: true, ReadUnsafe: true}}, []string{locales.ImportUnsafe()}, false},
		{"broken off", broken, []string{locales.ErrHistoryInterrupted(), locales.ImportTryAgain()}, true},
		{"signed out", fake.History{SupportErr: agent.ErrNotLoggedIn}, []string{locales.ErrNotLoggedIn(), locales.GoSignIn()}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newImportWindow(t)
			x.f.SetHistory(c.script)
			x.from(fakeName)
			x.untilText(c.want[0])
			x.shows(c.want...)
			if got := x.tt.HasText(locales.ImportID()); got != c.byID {
				t.Errorf("an ID can be entered: %v, want %v", got, c.byID)
			}
			if c.name == "signed out" {
				x.click(locales.GoSignIn())
				if x.dialogOpen() || !x.tt.HasText(locales.CloseSettings()) {
					t.Errorf("the settings do not open: %q", x.tt.Texts())
				}
			}
		})
	}
}

func TestImportArchived(t *testing.T) {
	x := newImportWindow(t)
	old := x.native("old")
	old.Result.Session.Archived = true
	x.f.SetHistory(history(wholeHistory, old))
	x.from(fakeName)
	x.untilText(locales.ImportEmpty())
	x.click(locales.ImportArchived())
	x.until("the archived one", func() bool { return x.tt.HasText(locales.ImportPick(about("old"), "old")) })
}

// What cannot be imported now says why, one by one, and is read again once
// the user asks.
func TestImportReviewProblems(t *testing.T) {
	x := newImportWindow(t)
	damaged, running := x.native("damaged"), x.native("running")
	damaged.Err = agent.ErrHistoryUnreliable
	running.Result.Session.Activity = agent.HistoryRunning
	x.f.SetHistory(history(wholeHistory, damaged, running))
	x.from(fakeName)
	x.until("the list", func() bool { return hasTextLike(x.tt, locales.ImportRunningMark()) })
	x.review(0, "damaged", "running")
	// The running one shows all the same.
	x.shows(locales.ErrHistoryUnreliable(), locales.ErrHistoryRunning(), locales.ImportMessages(3))
	x.uniqueLabels("the preview")

	x.f.SetHistory(history(wholeHistory, x.native("damaged"), x.native("running")))
	x.click(locales.ImportRereadLabel(about("running"), "running"))
	x.untilReady(1)
	x.lacksText(locales.ErrHistoryRunning())
	if len(x.wb.Sessions()) != 0 {
		t.Error("something was imported unasked")
	}
}

// A batch says of each what became of it: what changed is previewed again,
// what failed tried again, and each imported can be opened.
func TestImportBatch(t *testing.T) {
	x := newImportWindow(t)
	good, changed, gone := x.native("good"), x.native("changed"), x.native("gone")
	x.f.SetHistory(history(wholeHistory, good, changed, gone))
	x.from(fakeName)
	x.review(3, "good", "changed", "gone")

	changed = x.native("changed", agent.HistoryItem{Kind: agent.HistoryUser, Text: "more"})
	x.f.SetHistory(history(wholeHistory, good, changed))
	x.click(locales.ImportStart(3))
	x.until("the results", func() bool { return x.tt.HasText(locales.ImportRetry()) })
	x.shows(locales.ImportDone(), locales.ErrHistoryStale(), locales.ErrHistoryNotFound())
	x.uniqueLabels("the results")
	if n := len(x.wb.Sessions()); n != 1 {
		t.Fatalf("%d sessions, want the good one", n)
	}

	x.f.SetHistory(history(wholeHistory, good, changed, gone))
	x.click(locales.ImportRetry())
	x.until("the retry", func() bool { return len(x.wb.Sessions()) == 2 && x.tt.HasText(locales.ImportRecheck()) })
	x.lacksText(locales.ErrHistoryNotFound())

	x.click(locales.ImportRecheck())
	x.untilReady(1)
	x.shows(locales.ImportMessages(4))
	x.click(locales.ImportStart(1))
	x.until("the changed one", func() bool { return x.count(locales.ImportDone()) == 3 })
	x.lacksText(locales.ImportRecheck(), locales.ImportRetry())

	x.click(locales.ImportOpenLabel(about("good"), "good"))
	if x.dialogOpen() || !hasTextLike(x.tt, "answer good") {
		t.Errorf("not open: %q", x.tt.Texts())
	}
	if n := len(x.wb.Sessions()); n != 3 {
		t.Errorf("%d sessions", n)
	}
}

// One imported cannot be opened while the next is still read: that would close
// the dialog, and cancel the rest.
func TestImportOpenWaitsForBatch(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(wholeHistory, x.native("a"), x.native("b")))
	x.from(fakeName)
	x.review(2, "a", "b")

	// The change that tells of the first comes before the second is read.
	held := make(chan func(), 1)
	var once sync.Once
	defer x.wb.Subscribe(func(c workbench.Change) {
		if c.SessionID != "" {
			once.Do(func() { held <- x.f.HoldHistory() })
		}
	})()
	x.click(locales.ImportStart(2))
	x.until("the second reading", func() bool {
		return exactly(x.tt, locales.ImportProgress(1, 2)) && x.f.OpenHistories() == 1
	})
	x.shows(locales.ImportDone(), locales.ImportWorking())
	x.uniqueLabels("the results under way")

	open := locales.ImportOpenLabel(about("a"), "a")
	_ = x.tt.Click(open) // whether it says so or not, nothing may come of it
	x.frame()
	if !exactly(x.tt, locales.ImportResults()) || x.f.OpenHistories() != 1 {
		t.Fatalf("opening the first ended the batch: %q", x.tt.Texts())
	}

	(<-held)()
	x.until("the end", func() bool { return x.count(locales.ImportDone()) == 2 && exactly(x.tt, locales.ImportClose()) })
	x.click(open)
	if x.dialogOpen() || !hasTextLike(x.tt, "answer a") || len(x.wb.Sessions()) != 2 {
		t.Errorf("%d sessions; the window shows %q", len(x.wb.Sessions()), x.tt.Texts())
	}
}

// Stopping imports no more, and the rest can be tried again.
func TestImportStop(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(wholeHistory, x.native("a"), x.native("b")))
	x.from(fakeName)
	x.review(2, "a", "b")
	release := x.f.HoldHistory()
	x.click(locales.ImportStart(2))
	x.until("the reading", func() bool { return x.f.OpenHistories() == 1 })
	x.shows(locales.ImportProgress(0, 2), locales.ImportWorking(), locales.ImportWaiting())
	x.click(locales.ImportStop())
	x.until("the end", func() bool { return x.count(locales.ImportCanceled()) == 2 })
	release()
	if len(x.wb.Sessions()) != 0 || x.f.OpenHistories() != 0 {
		t.Errorf("%d sessions, %d histories open", len(x.wb.Sessions()), x.f.OpenHistories())
	}
	x.click(locales.ImportRetry())
	x.until("the retry", func() bool { return x.count(locales.ImportDone()) == 2 && exactly(x.tt, locales.ImportClose()) })
	x.click(locales.ImportClose())
	if x.dialogOpen() || len(x.wb.Sessions()) != 2 {
		t.Errorf("%d sessions; the window shows %q", len(x.wb.Sessions()), x.tt.Texts())
	}
}

// Closing the dialog, by Esc, or the window ends what is being read.
func TestImportCloseCancels(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(wholeHistory, x.native("a")))
	for _, way := range []struct {
		name  string
		leave func()
	}{
		{"Esc", func() { x.tt.Key(0, ui.KeyEscape); x.frame() }},
		{"the button", func() { x.click(locales.Cancel()) }},
		{"the window", x.sh.Close}, // last: nothing follows it
	} {
		x.from(fakeName)
		x.until("the list", func() bool { return x.tt.HasText(locales.ImportID()) && !hasTextLike(x.tt, locales.ImportLooking()) })
		release := x.f.HoldHistory()
		x.click(locales.ImportID())
		x.tt.Type("a")
		x.tt.Key(0, ui.KeyEnter)
		x.frame()
		x.until("the reading", func() bool { return x.f.OpenHistories() == 1 })
		way.leave()
		for deadline := time.Now().Add(5 * time.Second); x.f.OpenHistories() != 0; {
			if time.Now().After(deadline) {
				t.Fatalf("%s does not end the reading", way.name)
			}
			time.Sleep(5 * time.Millisecond)
		}
		release()
		x.frame()
		if x.dialogOpen() || len(x.wb.Sessions()) != 0 {
			t.Errorf("%s: %d sessions; the window shows %q", way.name, len(x.wb.Sessions()), x.tt.Texts())
		}
	}
}

// The menu, the ID and Enter do without the pointer. One that a session has
// leads to it, and what is no ID says so.
func TestImportByID(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(wholeHistory, x.native("a")))
	fold := locales.FoldWorkspace(filepath.Base(x.ws.Path))
	for range 32 {
		if x.tt.Focused(fold) {
			break
		}
		x.tt.Key(0, ui.KeyTab)
	}
	x.tt.Key(ui.Shift, ui.KeyF10)
	if err := x.tt.ChooseMenuItem(locales.ImportSessions()); err != nil {
		t.Fatal(err)
	}
	x.frame()
	enter := func(id string) {
		t.Helper()
		x.until("the ID field", func() bool { return x.tt.HasText(locales.ImportID()) })
		x.click(locales.ImportID())
		x.tt.Key(ui.Cmd, ui.KeyA)
		x.tt.Type(id)
		x.tt.Key(0, ui.KeyEnter)
		x.frame()
	}
	x.click(locales.ImportFrom(fakeName))
	enter("../a")
	x.untilText(locales.ErrNativeIDForm())
	x.click(locales.ImportBack())
	enter("nobody")
	x.untilText(locales.ErrHistoryNotFound())
	x.click(locales.ImportBack())
	enter("a")
	x.untilReady(1)
	x.click(locales.ImportStart(1))
	x.until("the session", func() bool { return !x.dialogOpen() && len(x.wb.Sessions()) == 1 })

	x.from(fakeName)
	x.untilText(locales.ImportEmpty()) // it is no candidate any more
	enter("a")
	x.untilText(locales.ImportExisting())
	x.click(locales.ImportOpenLabel("a", "a"))
	if x.dialogOpen() || len(x.wb.Sessions()) != 1 {
		t.Errorf("%d sessions; the window shows %q", len(x.wb.Sessions()), x.tt.Texts())
	}
}

// An equal ID of another Agent is only suspected: the user decides.
func TestImportSuspected(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(wholeHistory, x.native("same")))
	theirs := x.native("same")
	theirs.Result.Session.Source.Agent = "second"
	x.other.SetHistory(history(wholeHistory, theirs))
	x.from(fakeName)
	x.review(1, "same")
	x.click(locales.ImportStart(1))
	x.until("the first", func() bool { return !x.dialogOpen() && len(x.wb.Sessions()) == 1 })

	x.from(second{}.Name())
	x.untilText(locales.ImportSuspectedMark())
	x.review(0, "same")
	x.shows(locales.ImportSuspected())
	x.click(locales.ImportDistinctLabel(about("same"), "same"))
	x.untilReady(1)
	x.click(locales.ImportStart(1))
	x.until("the second", func() bool { return !x.dialogOpen() && len(x.wb.Sessions()) == 2 })
}

// What cannot be resumed is marked in the list and the session, which has no
// composer.
func TestImportReadOnly(t *testing.T) {
	x := newImportWindow(t)
	x.f.SetHistory(history(agent.HistorySupport{List: true, Read: true}, x.native("a")))
	x.from(fakeName)
	x.review(1, "a")
	x.shows(locales.ImportViewOnly(), locales.ImportNoGaps())
	x.click(locales.ImportStart(1))
	x.until("the session", func() bool { return !x.dialogOpen() && len(x.wb.Sessions()) == 1 })
	x.frame()
	x.shows("answer a", locales.ImportedNote())
	if !x.tt.HasText(locales.ImportedReadOnlyMark(about("a"))) {
		t.Errorf("the sidebar does not mark it: %q", x.tt.Texts())
	}
	if x.tt.HasText(locales.MessageAgent(fakeName)) {
		t.Error("it has a composer")
	}
	x.click(locales.SessionMore())
	if menu := x.tt.Menu(); slices.Contains(menu, locales.Compact()) || !slices.Contains(menu, locales.RenameMenu()) {
		t.Errorf("menu = %q", menu)
	}
	x.tt.Key(0, ui.KeyEscape)
	x.frame()
	x.hover("answer a")
	if !x.tt.HasText(locales.CopyMessage("3")) || x.tt.HasText(locales.QuoteMessage("3")) {
		t.Errorf("the message's actions: %q", x.tt.Texts())
	}
}
