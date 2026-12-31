package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// Whether a goal was met is not on stream-json's output (Claude Code
// 2.1.358): only the session's own record on disk says so, in lines of type
// "attachment" that hold a goal_status. aibo looks there once a turn for a
// goal ended, and reads nothing else of it. The record is no documented
// interface: what it does not say leaves the goal unsaid.

const (
	// recordWait is how long after a turn's result its verdict may take to be
	// written, recordPoll how often aibo looks.
	recordWait = 2 * time.Second
	recordPoll = 100 * time.Millisecond
	// recordTail is how much of the end of the record is looked through.
	recordTail = 8 << 20
)

// goalStatus is what the record says of a goal: set (a sentinel, not met),
// not met yet, met, or cleared (a sentinel, met).
type goalStatus struct {
	Type       string `json:"type"`
	Met        bool   `json:"met"`
	Sentinel   bool   `json:"sentinel"`
	Condition  string `json:"condition"`
	Reason     string `json:"reason"`
	Iterations int    `json:"iterations"`
}

// goal is what a turn that is over leaves of the goal, nil for none.
func (r goalStatus) goal(text string) *agent.Goal {
	g := &agent.Goal{Text: text, Status: agent.GoalWaiting, Checks: r.Iterations, Reason: r.Reason}
	switch {
	case r.Met && r.Sentinel:
		return nil
	case r.Met:
		g.Status = agent.GoalReached
	}
	return g
}

// configDir is the folder of Claude Code's settings and records, for a process
// with this environment.
func configDir(env []string) string {
	dir := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			dir = v
		}
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	return dir
}

// recordPath finds the record of a native session, "" when there is none.
func recordPath(config, id string) string {
	if config == "" || id == "" || id != filepath.Base(id) {
		return ""
	}
	projects := filepath.Join(config, "projects")
	es, err := os.ReadDir(projects)
	if err != nil {
		return ""
	}
	for _, e := range es {
		p := filepath.Join(projects, e.Name(), id+".jsonl")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// lastGoalStatus is the last the record at path says of a goal, unless that is
// from before since.
func lastGoalStatus(path string, since time.Time) (goalStatus, bool) {
	f, err := os.Open(path)
	if err != nil {
		return goalStatus{}, false
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > recordTail {
		f.Seek(-recordTail, io.SeekEnd)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return goalStatus{}, false
	}
	for len(b) > 0 {
		i := bytes.LastIndexByte(b, '\n')
		line := b[i+1:]
		b = b[:max(i, 0)]
		if !bytes.Contains(line, []byte(`"goal_status"`)) {
			continue
		}
		var l struct {
			Type       string     `json:"type"`
			Timestamp  time.Time  `json:"timestamp"`
			Attachment goalStatus `json:"attachment"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "attachment" || l.Attachment.Type != "goal_status" {
			continue // cut short, or words that only mention it
		}
		return l.Attachment, !l.Timestamp.Before(since)
	}
	return goalStatus{}, false
}

// verdict tells what became of the goal whose turn has just ended, when the
// output did not say. It waits for the record, but not long.
func (s *session) verdict() []agent.Event {
	s.mu.Lock()
	g, id, since, completed := s.parser.goal, s.parser.native, s.parser.since, s.parser.completed
	asked := s.parser.unsaid
	s.parser.unsaid = false
	s.mu.Unlock()
	if !asked || g == nil {
		return nil
	}
	path := recordPath(s.config, id)
	var r goalStatus
	ok := false
	for end := time.Now().Add(s.recordWait); path != ""; time.Sleep(recordPoll) {
		r, ok = lastGoalStatus(path, since)
		ok = ok && strings.TrimSpace(r.Condition) == strings.TrimSpace(g.Text)
		s.mu.Lock()
		over := s.closing || s.parser.goal != g
		s.mu.Unlock()
		// A turn that completed has a verdict, which may not be written yet.
		if ok && (r.Met || !completed) || over || !time.Now().Before(end) {
			break
		}
	}
	if !ok {
		s.log.Info("the session's record does not say what became of the goal", "found", path != "")
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parser.goal != g {
		return nil // another was set meanwhile
	}
	s.parser.goal = r.goal(g.Text)
	return s.parser.report()
}
