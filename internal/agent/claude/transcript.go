package claude

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/chldu2000/aibo/internal/agent"
)

// Claude Code offers no query for its past sessions (2.1.358), so aibo reads
// their records on disk, and only reads (docs/adr/0016): the files
// <config>/projects/<the workspace's path, encoded>/<session ID>.jsonl.
// Subagents' records have other names or lie deeper, and are left alone.
//
// This file finds the records. transcript_scan.go reads one, transcript_tree.go
// tells which of its messages the conversation is made of, and
// transcript_items.go what they say.

var _ agent.HistoryProvider = (*Agent)(nil)

const (
	// transcriptPage is how many records a page of the list looks at when the
	// query does not say, transcriptPageMax the most it does.
	transcriptPage    = 20
	transcriptPageMax = 200
	// transcriptTail is how much of a record's end the list looks at.
	transcriptTail = 64 << 10
	// transcriptTries is how often a record that is being written is read,
	// transcriptWait how long after each other.
	transcriptTries = 3
	transcriptWait  = 200 * time.Millisecond
	// projectNameMax is the length from which Claude Code cuts the name of a
	// project's directory, adding "-" and a hash. Which hash depends on how it
	// was built, so aibo goes by the rest and the records' cwd.
	projectNameMax = 200
)

// nativeID is what Claude Code names a session. Nothing else gets into a path.
var nativeID = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// historySetup is the executable, the config directory its sessions use, and
// the diagnostic log.
func (a *Agent) historySetup() (exe, config string, log *slog.Logger) {
	a.mu.Lock()
	defer a.mu.Unlock()
	log = a.log
	if log == nil {
		log = agent.Discard
	}
	return a.path, configDir(append(os.Environ(), a.env...)), log
}

// HistorySupport: the records can be read without Claude Code, which only
// resuming needs. It keeps no archive.
func (a *Agent) HistorySupport(ctx context.Context, _ string) (agent.HistorySupport, error) {
	if err := ctx.Err(); err != nil {
		return agent.HistorySupport{}, err
	}
	exe, _, _ := a.historySetup()
	return agent.HistorySupport{List: true, Read: true, Resume: exe != ""}, nil
}

// ListHistory looks at the records of the workspace, the last written first,
// Limit of them a page: those left out make a page shorter.
func (a *Agent) ListHistory(ctx context.Context, q agent.HistoryQuery) (agent.HistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return agent.HistoryPage{}, err
	}
	if q.Archived {
		return agent.HistoryPage{}, agent.ErrHistoryUnsupported
	}
	_, config, log := a.historySetup()
	root, err := openProjects(config)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.HistoryPage{}, nil // it has run nowhere yet
	}
	if err != nil {
		return agent.HistoryPage{}, interrupted(err)
	}
	defer root.Close()
	places, dirs, err := projectDirs(root, q.Workspace)
	if err != nil {
		return agent.HistoryPage{}, err
	}
	files, err := transcriptFiles(root, dirs)
	if err != nil {
		return agent.HistoryPage{}, err
	}
	if q.Cursor != "" {
		last, err := cursorFile(q.Cursor)
		if err != nil {
			return agent.HistoryPage{}, err
		}
		files = slices.DeleteFunc(files, func(f transcriptFile) bool { return f.compare(last) <= 0 })
	}
	limit := q.Limit
	if limit <= 0 {
		limit = transcriptPage
	}
	limit = min(limit, transcriptPageMax)
	var page agent.HistoryPage
	if len(files) > limit {
		files = files[:limit]
		page.Next = files[limit-1].cursor()
	}
	skipped := map[string]int{}
	for _, f := range files {
		s, why, err := f.session(ctx, root, places)
		if err != nil {
			return agent.HistoryPage{}, err
		}
		if why != "" {
			skipped[why]++
			continue
		}
		page.Sessions = append(page.Sessions, s)
	}
	if len(skipped) > 0 {
		log.Info("native sessions left out of the list", "reasons", skipped)
	}
	slices.SortStableFunc(page.Sessions, func(a, b agent.HistorySession) int { return b.ActiveAt.Compare(a.ActiveAt) })
	return page, nil
}

// ReadHistory reads a record twice through one open file: first for which
// messages make up the conversation, then for what those say.
func (a *Agent) ReadHistory(ctx context.Context, ref agent.HistoryRef, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.HistoryResult{}, err
	}
	id := strings.ToLower(ref.ID)
	if !nativeID.MatchString(id) {
		return agent.HistoryResult{}, agent.ErrHistoryNotFound
	}
	_, config, log := a.historySetup()
	root, err := openProjects(config)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.HistoryResult{}, agent.ErrHistoryNotFound
	}
	if err != nil {
		return agent.HistoryResult{}, interrupted(err)
	}
	defer root.Close()
	places, dirs, err := projectDirs(root, ref.Workspace)
	if err != nil {
		return agent.HistoryResult{}, err
	}
	for _, dir := range dirs {
		name := filepath.Join(dir, id+".jsonl")
		if st, err := root.Lstat(name); err != nil || !st.Mode().IsRegular() {
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return agent.HistoryResult{}, interrupted(err)
			}
			continue
		}
		f, t, err := settledTranscript(ctx, root, name, id, places, waitTranscript)
		if errors.Is(err, agent.ErrHistoryWorkspace) {
			continue // another path may be encoded the same
		}
		if err != nil {
			return agent.HistoryResult{}, err
		}
		defer f.Close()
		return t.hand(ctx, f, log, yield)
	}
	if recorded(root, id) {
		return agent.HistoryResult{}, agent.ErrHistoryWorkspace
	}
	return agent.HistoryResult{}, agent.ErrHistoryNotFound
}

// settledTranscript opens a record and reads which messages it is made of,
// again after a pause while it is being written.
func settledTranscript(ctx context.Context, root *os.Root, name, id string, places []string, pause func(context.Context) error) (*os.File, *transcript, error) {
	for try := 1; ; try++ {
		f, err := root.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, agent.ErrHistoryNotFound
		}
		if err != nil {
			return nil, nil, interrupted(err)
		}
		t, err := readTranscript(ctx, f, id, places)
		if err == nil {
			return f, t, nil
		}
		f.Close()
		if !errors.Is(err, agent.ErrHistoryChanging) || try == transcriptTries {
			return nil, nil, err
		}
		if err := pause(ctx); err != nil {
			return nil, nil, err
		}
	}
}

func waitTranscript(ctx context.Context) error {
	select {
	case <-time.After(transcriptWait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// openProjects opens the directory of all records. No name opened through it
// leads out of it, by a symbolic link either.
func openProjects(config string) (*os.Root, error) {
	if config == "" {
		return nil, errors.New("no config directory")
	}
	return os.OpenRoot(filepath.Join(config, "projects"))
}

// interrupted is a failure of the file system, without the path it names.
func interrupted(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("%w: %w", agent.ErrHistoryInterrupted, err)
}

// projectDirs are the directories that may hold the records of a workspace,
// and the paths Claude Code may know it by. Different paths can be encoded the
// same: only a record's cwd tells whose it is.
func projectDirs(root *os.Root, workspace string) (places, dirs []string, err error) {
	if workspace == "" {
		return nil, nil, agent.ErrHistoryWorkspace
	}
	places = samePlaces(workspace)
	es, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, interrupted(err)
	}
	for _, e := range es {
		if e.IsDir() && slices.ContainsFunc(places, func(p string) bool { return isProjectOf(e.Name(), p, runtime.GOOS == "windows") }) {
			dirs = append(dirs, e.Name())
		}
	}
	return places, dirs, nil
}

// projectName is how Claude Code encodes a path: each UTF-16 unit but ASCII
// letters and digits a "-".
func projectName(dir string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(dir)) {
		if u >= 'a' && u <= 'z' || u >= 'A' && u <= 'Z' || u >= '0' && u <= '9' {
			b.WriteByte(byte(u))
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// isProjectOf tells whether a directory of records may be that of the path dir.
func isProjectOf(name, dir string, windows bool) bool {
	want := projectName(dir)
	if windows { // which has "c:" as well as "C:"
		name, want = strings.ToLower(name), strings.ToLower(want)
	}
	if len(want) > projectNameMax {
		return strings.HasPrefix(name, want[:projectNameMax]+"-")
	}
	return name == want
}

// dirKey is what the spellings of a directory's path have in common.
func dirKey(dir string, windows bool) string {
	if !windows {
		return path.Clean(dir)
	}
	dir = strings.ToLower(strings.ReplaceAll(dir, `\`, "/"))
	dir = strings.TrimPrefix(dir, "//?/")
	if strings.HasPrefix(dir, "//") {
		return "/" + path.Clean(dir) // a share's, which Clean takes for a local one
	}
	return path.Clean(dir)
}

// ranIn tells whether the cwd of a record is one of a workspace's paths. The
// cwd is only compared, never looked up: it may name any place, as a share.
func ranIn(cwd string, places []string) bool {
	windows := runtime.GOOS == "windows"
	return cwd != "" && slices.ContainsFunc(places, func(p string) bool { return dirKey(p, windows) == dirKey(cwd, windows) })
}

// recorded tells whether any project has a record of the session.
func recorded(root *os.Root, id string) bool {
	es, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false
	}
	return slices.ContainsFunc(es, func(e fs.DirEntry) bool {
		if !e.IsDir() {
			return false
		}
		_, err := root.Lstat(filepath.Join(e.Name(), id+".jsonl"))
		return err == nil
	})
}

// transcriptFile is a record as its directory tells of it.
type transcriptFile struct {
	dir, id string
	mod     int64 // when it was last written, in Unix nanoseconds
}

// transcriptFiles are the records in dirs, in the list's order.
func transcriptFiles(root *os.Root, dirs []string) ([]transcriptFile, error) {
	var out []transcriptFile
	for _, dir := range dirs {
		es, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			return nil, interrupted(err)
		}
		for _, e := range es {
			id, ok := strings.CutSuffix(e.Name(), ".jsonl")
			if !ok || !nativeID.MatchString(id) || !e.Type().IsRegular() {
				continue // a subagent's, or none of Claude Code's sessions
			}
			if st, err := e.Info(); err == nil { // else it is gone by now
				out = append(out, transcriptFile{dir: dir, id: id, mod: st.ModTime().UnixNano()})
			}
		}
	}
	slices.SortFunc(out, transcriptFile.compare)
	return out, nil
}

// compare orders records: the last written first.
func (f transcriptFile) compare(g transcriptFile) int {
	return cmp.Or(cmp.Compare(g.mod, f.mod), strings.Compare(f.id, g.id))
}

// cursor names the record a page ended with, so that the next starts after it
// also when others were written meanwhile.
func (f transcriptFile) cursor() agent.HistoryCursor {
	return agent.HistoryCursor(strconv.FormatInt(f.mod, 10) + ":" + f.id)
}

func cursorFile(c agent.HistoryCursor) (transcriptFile, error) {
	mod, id, _ := strings.Cut(string(c), ":")
	n, err := strconv.ParseInt(mod, 10, 64)
	if err != nil || !nativeID.MatchString(id) {
		return transcriptFile{}, fmt.Errorf("%w: unknown cursor", agent.ErrHistoryInterrupted)
	}
	return transcriptFile{id: id, mod: n}, nil
}

// errFound ends the reading of a record early.
var errFound = errors.New("found")

// session is what the list tells of a record, from its first message and its
// end, or why it is left out. A damaged record is listed: reading it says so.
func (f transcriptFile) session(ctx context.Context, root *os.Root, places []string) (s agent.HistorySession, why string, err error) {
	file, err := root.Open(filepath.Join(f.dir, f.id+".jsonl"))
	if err != nil {
		return s, "unreadable", nil
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return s, "unreadable", nil
	}
	var first transcriptLine
	var titles transcriptTitles
	err = eachLine(ctx, io.NewSectionReader(file, 0, st.Size()), func(_ int64, raw []byte, _ bool) error {
		l, err := decodeLine(raw)
		if err != nil {
			return nil
		}
		titles.note(l, f.id)
		if l.isMessage() && !l.IsSidechain {
			first = l
			return errFound
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return s, "", ctx.Err()
	case err == nil:
		return s, "no messages", nil
	case !errors.Is(err, errFound):
		return s, "unreadable", nil
	case first.SessionID != f.id:
		return s, "another session's", nil
	case !ranIn(first.CWD, places):
		return s, "another directory's", nil
	}
	s = first.session(f.id)
	s.ActiveAt = time.Time{}
	from := max(0, st.Size()-transcriptTail)
	err = eachLine(ctx, io.NewSectionReader(file, from, st.Size()-from), func(_ int64, raw []byte, _ bool) error {
		l, err := decodeLine(raw)
		if err != nil {
			return nil // cut where the tail starts, or not finished
		}
		titles.note(l, f.id)
		if at := l.at(); l.isMessage() && !l.IsSidechain && at.After(s.ActiveAt) {
			s.ActiveAt = at
		}
		return nil
	})
	if ctx.Err() != nil {
		return s, "", ctx.Err()
	}
	if err != nil {
		return s, "unreadable", nil
	}
	if s.ActiveAt.IsZero() { // the last message is longer than the tail
		s.ActiveAt = st.ModTime()
	}
	s.Title = titles.title()
	return s, "", nil
}
