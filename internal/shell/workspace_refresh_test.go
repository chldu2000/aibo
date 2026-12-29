package shell_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	loading    = "正在读取…"
	refreshing = "正在刷新…"
	outdated   = "数据可能已过期"
)

// repo is a repository on disk whose files the test changes.
type repo struct {
	t    *testing.T
	root string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	args = append([]string{"-C", r.root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.autocrlf=false", "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v %s", args, err, out)
	}
	return string(out)
}

func (r repo) write(name, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, name), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r repo) remove(name string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.root, name)); err != nil {
		r.t.Fatal(err)
	}
}

// refreshed is a workbench with a session in root, and the hint its watcher
// gives, for the test to give once.
func refreshed(t *testing.T, root string) (wb *workbench.Workbench, x model.Session, hint func()) {
	t.Helper()
	hints := make(chan func(), 8)
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(nil)}, WatchWorkspace: func(ctx context.Context, _ string, hint func()) error {
		hints <- hint
		<-ctx.Done()
		return ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	ws, err := wb.AddWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	x, _ = wb.NewSession(ws.ID, fake.Kind, "")
	return wb, x, func() { (<-hints)() }
}

// panel is a session's own window with its details open on a page.
func panel(t *testing.T, wb *workbench.Workbench, x model.Session, page string, height int) *ui.Tester {
	t.Helper()
	sh := shell.New(wb, shell.Options{Only: x.ID})
	t.Cleanup(sh.Close)
	tt := ui.NewTester(sh.View, 1300, height)
	frame(tt)
	click(t, tt, "会话详情")
	click(t, tt, page)
	return tt
}

// draw shows one frame.
func draw(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(20 * time.Millisecond)
}

// steady draws frames until done, each of which must show no loading and
// hold ok.
func steady(t *testing.T, tt *ui.Tester, what string, ok, done func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		draw(tt)
		if tt.HasText(loading) || !ok() {
			t.Fatalf("%s: a frame lost what it showed: %q", what, tt.Texts())
		}
		if done() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s: never came: %q", what, tt.Texts())
		}
	}
}

// badge is the Git tab's count, -1 when it shows none: the only text that
// is a number.
func badge(tt *ui.Tester) int {
	for _, s := range tt.Texts() {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	}
	return -1
}

// document is what the editor in the panel holds.
func document(tt *ui.Tester, has string) (string, bool) {
	for _, a := range tt.AccessAll() {
		if a.Bounds.X > 600 && strings.Contains(a.Value, has) {
			return a.Value, true
		}
	}
	return "", false
}

// A change while a page shows leaves it in place until the new result
// comes, the Git tab's count with it, on each page.
func TestRefreshKeepsPage(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "alpha\n")
	r.write("b.txt", "beta\n")
	wb, x, hint := refreshed(t, r.root)
	tt := panel(t, wb, x, "工作区文件", 800)
	waitText(t, tt, "a.txt")
	for end := time.Now().Add(5 * time.Second); badge(tt) != 2; draw(tt) {
		if time.Now().After(end) {
			t.Fatalf("no count: %q", tt.Texts())
		}
		time.Sleep(time.Millisecond)
	}
	r.write("c.txt", "gamma\n")
	quietly := func() bool { return !tt.HasText(refreshing) && !tt.HasText(outdated) }
	hint()
	steady(t, tt, "files", func() bool { return exactly(tt, "a.txt") && badge(tt) >= 2 && quietly() },
		func() bool { return exactly(tt, "c.txt") && badge(tt) == 3 })

	// A file and its content; the same place in another workspace path does
	// not borrow it.
	click(t, tt, "a.txt")
	waitFrames(t, tt, "the preview", func() bool { _, ok := document(tt, "alpha"); return ok })
	r.write("a.txt", "alpha\nmore\n")
	wb.RefreshWorkspace(x.WorkspaceID)
	steady(t, tt, "preview", func() bool { _, ok := document(tt, "alpha"); return ok && quietly() },
		func() bool { _, ok := document(tt, "more"); return ok })
	click(t, tt, "返回")
	if err := tt.Click("b.txt"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, tt, "the other preview", func() bool {
		if _, ok := document(tt, "alpha"); ok {
			t.Fatal("another file's content shows")
		}
		_, ok := document(tt, "beta")
		return ok
	})
	// Gone, its content goes too, and stays gone.
	r.remove("b.txt")
	wb.RefreshWorkspace(x.WorkspaceID)
	waitFrames(t, tt, "the file gone", func() bool { _, ok := document(tt, "beta"); return !ok })
	if tt.HasText(outdated) {
		t.Errorf("a deleted file is called outdated: %q", tt.Texts())
	}

	click(t, tt, "Git 状态")
	waitText(t, tt, "?  a.txt")
	r.write("d.txt", "delta\n")
	wb.RefreshWorkspace(x.WorkspaceID)
	steady(t, tt, "changes", func() bool { return tt.HasText("?  a.txt") && badge(tt) >= 0 && quietly() },
		func() bool { return tt.HasText("?  d.txt") })
	// Truly none, the page says so.
	r.git("add", ".")
	r.git("commit", "-qm", "all")
	wb.RefreshWorkspace(x.WorkspaceID)
	steady(t, tt, "clean", quietly, func() bool { return tt.HasText("工作树干净") && badge(tt) == -1 })
}

// A preview read again keeps the caret where it was, and takes a file that
// became shorter than that.
func TestRefreshKeepsCaret(t *testing.T) {
	r := newRepo(t)
	lines := func(n int, last string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		return b.String() + last
	}
	r.write("a.txt", "base\n")
	r.git("add", ".")
	r.git("commit", "-qm", "base")
	r.write("a.txt", lines(200, "first"))
	wb, x, _ := refreshed(t, r.root)
	tt := panel(t, wb, x, "工作区文件", 800)
	waitText(t, tt, "a.txt")
	click(t, tt, "a.txt")
	editorName := func(has string) string {
		t.Helper()
		var name string
		waitFrames(t, tt, "no editor with "+has, func() bool {
			for _, a := range tt.AccessAll() {
				if a.Bounds.X > 600 && strings.Contains(a.Value, has) {
					name = a.Name
					return true
				}
			}
			return false
		})
		return name
	}
	reload := func(text, has string) {
		t.Helper()
		r.write("a.txt", text)
		wb.RefreshWorkspace(x.WorkspaceID)
		editorName(has)
		frame(tt)
	}
	// copied is the caret's line, from its start.
	copied := func() string {
		tt.SetClipboard("")
		tt.Key(0, ui.KeyHome)
		tt.Key(ui.Shift, ui.KeyEnd)
		tt.Key(ui.Cmd, ui.KeyC)
		frame(tt)
		return tt.Clipboard()
	}
	click(t, tt, editorName("first"))
	tt.Key(ui.Cmd, ui.KeyHome)
	for range 7 {
		tt.Key(0, ui.KeyDown)
	}
	frame(tt)
	before := copied()
	if !strings.HasPrefix(before, "line ") {
		t.Fatalf("the caret's line is %q", before)
	}
	reload(lines(200, "second"), "second")
	if got := copied(); got != before {
		t.Errorf("the caret went from %q to %q", before, got)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	reload("tiny", "tiny")
	tt.Key(0, ui.KeyUp)
	if got := copied(); got != "tiny" {
		t.Errorf("in the short file: %q", got)
	}
}

// waitFrames draws frames until cond holds.
func waitFrames(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: %q", what, tt.Texts())
		}
		draw(tt)
	}
}

// The refresh button shows it works until what the page shows was read
// again, keeping it; clicked again meanwhile, it still ends.
func TestRefreshButton(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "alpha\n")
	wb, x, _ := refreshed(t, r.root)
	tt := panel(t, wb, x, "Git 状态", 800)
	waitText(t, tt, "?  a.txt")
	r.write("b.txt", "beta\n")
	for range 3 {
		if err := tt.Click("刷新工作区"); err != nil {
			t.Fatal(err)
		}
		draw(tt)
	}
	draw(tt)
	if !tt.HasText(refreshing) {
		t.Errorf("the button shows no progress: %q", tt.Texts())
	}
	steady(t, tt, "refresh", func() bool { return tt.HasText("?  a.txt") }, func() bool { return !tt.HasText(refreshing) })
	if !tt.HasText("?  b.txt") {
		t.Errorf("ended before the new result: %q", tt.Texts())
	}
	// The window coming to the front refreshes without a word.
	wb.RefreshWorkspace(x.WorkspaceID)
	r.remove("b.txt")
	steady(t, tt, "silent refresh", func() bool { return tt.HasText("?  a.txt") && !tt.HasText(refreshing) },
		func() bool { wb.RefreshWorkspace(x.WorkspaceID); return !tt.HasText("?  b.txt") })
}

// Git failing leaves the list and says it may be out of date, until it
// works again.
func TestStaleChanges(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "alpha\n")
	r.git("add", "a.txt")
	wb, x, _ := refreshed(t, r.root)
	tt := panel(t, wb, x, "Git 状态", 800)
	waitText(t, tt, "A  a.txt")
	index := filepath.Join(r.root, ".git", "index")
	good, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte(strings.Repeat("broken", 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	listed := func() bool { return tt.HasText("A  a.txt") && badge(tt) == 1 }
	click(t, tt, "刷新工作区")
	steady(t, tt, "failure", listed, func() bool { return tt.HasText(outdated) && !tt.HasText(refreshing) })
	// Another page read well says nothing of it.
	click(t, tt, "工作区文件")
	waitText(t, tt, "a.txt")
	if tt.HasText(outdated) {
		t.Errorf("the files are called outdated: %q", tt.Texts())
	}
	click(t, tt, "Git 状态")
	if err := os.WriteFile(index, good, 0o600); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "刷新工作区")
	steady(t, tt, "recovery", listed, func() bool { return !tt.HasText(outdated) })
}

// Another workspace shows its own files from the first frame, never the
// last one's; back, the first one's again.
func TestRefreshSwitchesWorkspace(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	for dir, name := range map[string]string{one: "one.txt", two: "two.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wb, x, _ := refreshed(t, one)
	ws, _ := wb.AddWorkspace(two)
	y, _ := wb.NewSession(ws.ID, fake.Kind, "")
	sh := shell.New(wb, shell.Options{})
	defer sh.Close()
	sh.Open(x.ID)
	tt := ui.NewTester(sh.View, 1300, 800)
	frame(tt)
	click(t, tt, "会话详情")
	click(t, tt, "工作区文件")
	waitText(t, tt, "one.txt")
	for _, to := range []struct{ id, mine, other string }{{y.ID, "two.txt", "one.txt"}, {x.ID, "one.txt", "two.txt"}} {
		sh.Open(to.id)
		waitFrames(t, tt, to.mine, func() bool {
			draw(tt)
			if exactly(tt, to.other) {
				t.Fatalf("%s shows in the other workspace", to.other)
			}
			return exactly(tt, to.mine)
		})
	}
}

// Files change every 100 ms for ten seconds, others come, are staged and go,
// while four windows show the files, the changes, a preview and a diff. No
// frame loses what it showed, rows stay where they are, what is written
// shows meanwhile, and in the end all is as on disk, unasked.
func TestRefreshUnderWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("takes ten seconds")
	}
	r := newRepo(t)
	r.write("live.txt", "begin\n")
	for i := range 6 {
		r.write(fmt.Sprintf("x%d.txt", i), "old\n")
	}
	r.git("add", ".")
	r.git("commit", "-qm", "base")
	// Staged, they are the first group, in the order of their names.
	for i := range 60 {
		r.write(fmt.Sprintf("a%02d.txt", i), "staged\n")
	}
	r.git("add", ".")
	r.write("live.txt", "tick\n")
	// The app's watcher: cmd/aibo/workspace_watch.go.
	wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(nil)}, WatchWorkspace: func(ctx context.Context, dir string, changed func()) error {
		watcher, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{Recursive: true, HintsOnly: true, Debounce: 150 * time.Millisecond, MaxDelay: time.Second,
			Ignore: func(name string, isDir bool) bool {
				return isDir && strings.HasPrefix(name, ".git/") && name != ".git/refs"
			}})
		if err != nil {
			return err
		}
		defer watcher.Close()
		changed()
		for {
			if _, err := watcher.Next(ctx); err != nil {
				return err
			}
			changed()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	ws, _ := wb.AddWorkspace(r.root)
	x, _ := wb.NewSession(ws.ID, fake.Kind, "")

	const height = 900 // as reach has it
	files, changes := panel(t, wb, x, "工作区文件", height), panel(t, wb, x, "Git 状态", height)
	preview, diff := panel(t, wb, x, "工作区文件", height), panel(t, wb, x, "Git 状态", height)
	for _, tt := range []*ui.Tester{files, preview} {
		waitText(t, tt, "live.txt")
	}
	for _, tt := range []*ui.Tester{changes, diff} {
		waitText(t, tt, "M  live.txt")
	}
	reach(t, preview, "live.txt")
	click(t, preview, "live.txt")
	reach(t, diff, "M  live.txt")
	click(t, diff, "M  live.txt")
	waitFrames(t, preview, "the preview", func() bool { _, ok := document(preview, "tick"); return ok })
	waitFrames(t, diff, "the diff", func() bool { return !diff.HasText(loading) })
	reach(t, files, "a45.txt")
	reach(t, changes, "A  a45.txt")
	frame(files)
	frame(changes)
	fileRow, _ := files.Find("a45.txt")
	changeRow, _ := changes.Find("A  a45.txt")
	windows := map[string]*ui.Tester{"files": files, "changes": changes, "preview": preview, "diff": diff}

	counts, texts := map[int]bool{}, map[string]bool{}
	frames := 0
	look := func() {
		t.Helper()
		frames++
		for name, tt := range windows {
			draw(tt)
			switch {
			case tt.HasText(loading), tt.HasText(refreshing), tt.HasText("工作树干净"), tt.HasText("目录为空"), tt.HasText("选中的改动已消失"):
				t.Fatalf("%s: frame %d: %q", name, frames, tt.Texts())
			case badge(tt) < 60:
				t.Fatalf("%s: frame %d: the count is %d", name, frames, badge(tt))
			}
		}
		if row, _ := files.Find("a45.txt"); row != fileRow {
			t.Fatalf("frame %d: the file moved from %v to %v", frames, fileRow, row)
		}
		if row, _ := changes.Find("A  a45.txt"); row != changeRow {
			t.Fatalf("frame %d: the change moved from %v to %v", frames, changeRow, row)
		}
		counts[badge(changes)] = true
		if text, ok := document(preview, "tick"); ok {
			texts[text] = true
		}
	}
	start := time.Now()
	for i := 0; time.Since(start) < 10*time.Second; i++ {
		r.write("live.txt", fmt.Sprintf("tick t%d\n", i))
		if i%10 == 0 {
			r.write(fmt.Sprintf("z%02d.txt", i/10), "new\n")
		}
		if i%20 == 5 {
			r.git("add", fmt.Sprintf("z%02d.txt", i/10))
		}
		if i%15 == 7 && i/15 < 6 {
			r.remove(fmt.Sprintf("x%d.txt", i/15))
		}
		for next := start.Add(time.Duration(i+1) * 100 * time.Millisecond); ; {
			look()
			if !time.Now().Before(next) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Logf("%d frames of each window, %d counts and %d previews seen meanwhile", frames, len(counts), len(texts))
	if len(counts) < 4 || len(texts) < 4 {
		t.Errorf("the changes did not show while they went on: counts %v, %d previews", counts, len(texts))
	}

	want := len(strings.Split(strings.TrimSpace(r.git("status", "--porcelain", "--untracked-files=all")), "\n"))
	entries, err := os.ReadDir(r.root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != ".git" {
			names = append(names, e.Name())
		}
	}
	last, _ := os.ReadFile(filepath.Join(r.root, "live.txt"))
	settled := func() bool {
		var shown []string
		for _, s := range files.Texts() {
			if strings.HasSuffix(s, ".txt") {
				shown = append(shown, s)
			}
		}
		text, _ := document(preview, "tick")
		return slices.Equal(shown, names) && badge(changes) == want && badge(files) == want && text == string(last)
	}
	for end := time.Now().Add(8 * time.Second); !settled(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not as on disk: %d changes of %d, files %q of %q", badge(changes), want, files.Texts(), names)
		}
		look()
	}
}
