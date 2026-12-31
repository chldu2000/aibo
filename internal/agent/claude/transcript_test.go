package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// The session and the directory of the samples in testdata/history. The
// directory exists nowhere.
const (
	transcriptID        = "00000000-0000-4000-8000-000000000001"
	transcriptWorkspace = "/synthetic/workspace"
)

// transcriptHome is an Agent whose config directory is empty.
func transcriptHome(t *testing.T) (a *Agent, config string) {
	t.Helper()
	config = t.TempDir()
	a = New("claude")
	a.Configure("claude", []string{"CLAUDE_CONFIG_DIR=" + config})
	return a, config
}

// keepTranscript writes a record into a project's directory.
func keepTranscript(t *testing.T, config, project, id string, record []byte) string {
	t.Helper()
	dir := filepath.Join(config, "projects", project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(name, record, 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

func transcriptSample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "history", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readTranscriptItems(a *Agent, id, workspace string) ([]agent.HistoryItem, agent.HistoryResult, error) {
	var items []agent.HistoryItem
	r, err := a.ReadHistory(context.Background(), agent.HistoryRef{ID: id, Workspace: workspace}, func(b []agent.HistoryItem) error {
		items = append(items, b...)
		return nil
	})
	return items, r, err
}

// readRecord reads a record of the samples' session.
func readRecord(t *testing.T, record []byte) ([]agent.HistoryItem, agent.HistoryResult, error) {
	t.Helper()
	a, config := transcriptHome(t)
	keepTranscript(t, config, projectName(transcriptWorkspace), transcriptID, record)
	return readTranscriptItems(a, transcriptID, transcriptWorkspace)
}

func transcriptIDs(items []agent.HistoryItem) []string {
	var ids []string
	for _, it := range items {
		if it.Kind != agent.HistoryMissing && (len(ids) == 0 || ids[len(ids)-1] != it.NativeID) {
			ids = append(ids, it.NativeID)
		}
	}
	return ids
}

func TestTranscriptSamples(t *testing.T) {
	for _, c := range historyCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			a, config := transcriptHome(t)
			sample := transcriptSample(t, c.Name)
			name := keepTranscript(t, config, projectName(transcriptWorkspace), transcriptID, sample)
			before, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}

			page, err := a.ListHistory(context.Background(), agent.HistoryQuery{Workspace: transcriptWorkspace})
			if err != nil || (len(page.Sessions) == 1) != c.Listed || page.Next != "" {
				t.Errorf("list = %+v, %v", page, err)
			}
			items, r, err := readTranscriptItems(a, transcriptID, transcriptWorkspace)
			want := map[string]error{"defer": agent.ErrHistoryChanging, "refuse": agent.ErrHistoryUnreliable, "unlisted": agent.ErrHistoryEmpty}[c.Verdict]
			if !errors.Is(err, want) {
				t.Fatalf("read: %v, want %v", err, want)
			}
			if c.Verdict != "import" && len(items) > 0 {
				t.Errorf("handed on %v", transcriptIDs(items))
			}
			if c.Verdict == "import" {
				if got := transcriptIDs(items); !c.matches(got) {
					t.Errorf("messages = %v, want %v", got, c.Want)
				}
				if r.Version == "" || r.Session.ID != transcriptID || r.Session.Workspace != transcriptWorkspace || r.Session.CreatedAt.IsZero() {
					t.Errorf("result = %+v", r)
				}
				gap := len(items) > 0 && items[0].Gap != nil && items[0].Gap.Kind == agent.HistoryGapCompacted
				if gap != (c.Summary != "") {
					t.Errorf("a gap before it: %v", gap)
				}
				for _, it := range items {
					if (it.Kind == agent.HistoryCompaction) != (it.NativeID == c.Summary && it.Kind != agent.HistoryMissing) {
						t.Errorf("%s is %s", it.NativeID, it.Kind)
					}
				}
			}

			after, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if now, err := os.ReadFile(name); err != nil || !bytes.Equal(now, sample) || !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("the record was changed: %v", err)
			}
		})
	}
}

func TestProjectNames(t *testing.T) {
	long := "/w/" + strings.Repeat("a", 300)
	cut := "-w-" + strings.Repeat("a", projectNameMax-3)
	for _, c := range []struct {
		name, dir string
		windows   bool
		want      bool
	}{
		{"-Users-me-my-app-v1-2", "/Users/me/my app/v1.2", false, true},
		{"-private-tmp-a-b", "/private/tmp/a_b", false, true},
		{"C--Users-me-app", `C:\Users\me\app`, true, true},
		{"c--Users-me-app", `C:\Users\me\app`, true, true},
		{"-users-me", "/Users/me", false, false},
		{"-w---", "/w/项目", false, true},
		{"-w---", "/w/😀", false, true}, // two UTF-16 units
		{"-w-app-worktrees-x", "/w/app", false, false},
		{cut + "-1x2y3z", long, false, true},
		{cut, long, false, false},
		{cut[:len(cut)-1] + "b-1x2y3z", long, false, false},
	} {
		if got := isProjectOf(c.name, c.dir, c.windows); got != c.want {
			t.Errorf("isProjectOf(%q, %q, %v) = %v", c.name, c.dir, c.windows, got)
		}
	}
}

func TestDirKeys(t *testing.T) {
	for _, c := range []struct {
		a, b    string
		windows bool
		same    bool
	}{
		{`C:\Work\App`, `c:\work\app\`, true, true},
		{`C:\Work\App`, `C:/Work/App`, true, true},
		{`C:\Work\App`, `\\?\C:\Work\App`, true, true},
		{`\\host\share`, `\host\share`, true, false},
		{"/work/app", "/work/app/", false, true},
		{"/work/app", "/Work/app", false, false},
		{"/work/a-b", "/work/a/b", false, false},
	} {
		if got := dirKey(c.a, c.windows) == dirKey(c.b, c.windows); got != c.same {
			t.Errorf("%q and %q the same: %v", c.a, c.b, got)
		}
	}
}

func TestTranscriptElsewhere(t *testing.T) {
	sample := transcriptSample(t, "linear")
	a, config := transcriptHome(t)
	if _, _, err := readTranscriptItems(a, transcriptID, transcriptWorkspace); !errors.Is(err, agent.ErrHistoryNotFound) {
		t.Errorf("without any project: %v", err)
	}
	if page, err := a.ListHistory(context.Background(), agent.HistoryQuery{Workspace: transcriptWorkspace}); err != nil || len(page.Sessions) != 0 {
		t.Errorf("without any project: %+v, %v", page, err)
	}
	keepTranscript(t, config, projectName(transcriptWorkspace), transcriptID, sample)

	for name, c := range map[string]struct {
		id, workspace string
		want          error
	}{
		"unknown":              {"00000000-0000-4000-8000-000000000002", transcriptWorkspace, agent.ErrHistoryNotFound},
		"a path":               {"../" + projectName(transcriptWorkspace) + "/" + transcriptID, transcriptWorkspace, agent.ErrHistoryNotFound},
		"empty":                {"", transcriptWorkspace, agent.ErrHistoryNotFound},
		"another directory":    {transcriptID, "/synthetic/other", agent.ErrHistoryWorkspace},
		"a directory above":    {transcriptID, "/synthetic", agent.ErrHistoryWorkspace},
		"a worktree in it":     {transcriptID, transcriptWorkspace + "/.claude/worktrees/x", agent.ErrHistoryWorkspace},
		"one encoded the same": {transcriptID, "/synthetic-workspace", agent.ErrHistoryWorkspace},
		"no directory":         {transcriptID, "", agent.ErrHistoryWorkspace},
	} {
		items, _, err := readTranscriptItems(a, c.id, c.workspace)
		if !errors.Is(err, c.want) || len(items) > 0 {
			t.Errorf("%s: %d items, %v, want %v", name, len(items), err, c.want)
		}
	}
	page, err := a.ListHistory(context.Background(), agent.HistoryQuery{Workspace: "/synthetic-workspace"})
	if err != nil || len(page.Sessions) != 0 {
		t.Errorf("listed for a directory encoded the same: %+v, %v", page, err)
	}

	// The file's name and the messages have to name the same session.
	other := "00000000-0000-4000-8000-000000000003"
	keepTranscript(t, config, projectName(transcriptWorkspace), other, sample)
	if _, _, err := readTranscriptItems(a, other, transcriptWorkspace); !errors.Is(err, agent.ErrHistoryUnreliable) {
		t.Errorf("a record of another session: %v", err)
	}
}

func TestTranscriptLinksAreNotFollowed(t *testing.T) {
	sample := transcriptSample(t, "linear")
	a, config := transcriptHome(t)
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, sample, 0o644); err != nil {
		t.Fatal(err)
	}
	name := keepTranscript(t, config, projectName(transcriptWorkspace), transcriptID, sample)
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, name); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if items, _, err := readTranscriptItems(a, transcriptID, transcriptWorkspace); !errors.Is(err, agent.ErrHistoryWorkspace) || len(items) > 0 {
		t.Errorf("read through a link: %d items, %v", len(items), err)
	}
	if page, err := a.ListHistory(context.Background(), agent.HistoryQuery{Workspace: transcriptWorkspace}); err != nil || len(page.Sessions) > 0 {
		t.Errorf("listed through a link: %+v, %v", page, err)
	}
}

func TestTranscriptOfALongPath(t *testing.T) {
	workspace := "/synthetic/" + strings.Repeat("long/", 60) + "workspace"
	record := bytes.ReplaceAll(transcriptSample(t, "linear"), []byte(transcriptWorkspace), []byte(workspace))
	a, config := transcriptHome(t)
	name := projectName(workspace)[:projectNameMax]
	// One cut the same, of another path.
	keepTranscript(t, config, name+"-aaaaaa", transcriptID, transcriptSample(t, "linear"))
	keepTranscript(t, config, name+"-bbbbbb", transcriptID, record)
	items, r, err := readTranscriptItems(a, transcriptID, workspace)
	if err != nil || len(items) != 4 || r.Session.Workspace != workspace {
		t.Errorf("%d items, %+v, %v", len(items), r, err)
	}
}

func TestListTranscripts(t *testing.T) {
	a, config := transcriptHome(t)
	project := projectName(transcriptWorkspace)
	sample := transcriptSample(t, "linear")
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	when := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	for n := 1; n <= 5; n++ {
		record := bytes.ReplaceAll(sample, []byte(transcriptID), []byte(id(n)))
		if n == 5 {
			record = append(bytes.TrimSpace(record), []byte("\n"+
				`{"type":"custom-title","customTitle":"mine","sessionId":"`+id(n)+`"}`+"\n"+
				`{"type":"ai-title","aiTitle":"generated","sessionId":"`+id(n)+`"}`+"\n")...)
		}
		name := keepTranscript(t, config, project, id(n), record)
		if err := os.Chtimes(name, when, when.Add(time.Duration(n)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	// A subagent's records are not sessions.
	keepTranscript(t, config, project, "agent-0123456789abcdef", sample)
	keepTranscript(t, config, filepath.Join(project, id(1), "subagents"), "agent-0123456789abcdef", sample)

	var got []string
	q := agent.HistoryQuery{Workspace: transcriptWorkspace, Limit: 2}
	for pages := 1; ; pages++ {
		page, err := a.ListHistory(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range page.Sessions {
			got = append(got, s.ID)
			if s.Source.Agent != Kind || s.Workspace != transcriptWorkspace || s.CreatedAt.Second() != 1 || s.ActiveAt.Second() != 4 {
				t.Errorf("listed %+v", s)
			}
			if want := map[string]string{id(5): "mine"}[s.ID]; s.Title != want {
				t.Errorf("%s has the title %q", s.ID, s.Title)
			}
		}
		if page.Next == "" {
			if pages != 3 {
				t.Errorf("%d pages", pages)
			}
			break
		}
		if pages == 3 {
			t.Fatal("the pages do not end")
		}
		q.Cursor = page.Next
	}
	if want := []string{id(5), id(4), id(3), id(2), id(1)}; !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}

	q.Cursor = "../x"
	if _, err := a.ListHistory(context.Background(), q); !errors.Is(err, agent.ErrHistoryInterrupted) {
		t.Errorf("an unknown cursor: %v", err)
	}
	if _, err := a.ListHistory(context.Background(), agent.HistoryQuery{Workspace: transcriptWorkspace, Archived: true}); !errors.Is(err, agent.ErrHistoryUnsupported) {
		t.Errorf("archived: %v", err)
	}
}

func TestTranscriptSupport(t *testing.T) {
	a, _ := transcriptHome(t)
	got, err := a.HistorySupport(context.Background(), transcriptWorkspace)
	if err != nil || got != (agent.HistorySupport{List: true, Read: true, Resume: true}) {
		t.Errorf("support = %+v, %v", got, err)
	}
	a.Configure("", nil)
	if got, err := a.HistorySupport(context.Background(), transcriptWorkspace); err != nil || !got.Read || got.Resume {
		t.Errorf("without Claude Code: %+v, %v", got, err)
	}
}
