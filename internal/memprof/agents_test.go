package memprof

import (
	"errors"
	"testing"
	"time"
)

// fakeSystem is a process table a test changes between samples.
type fakeSystem struct {
	procs   map[uint32]*fakeProc
	denied  map[uint32]bool
	open    int   // handles open
	listErr error // what List fails with
}

type fakeProc struct {
	entry    procEntry
	created  time.Time
	exitedAt time.Time
	code     uint32
	private  uint64
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{procs: map[uint32]*fakeProc{}, denied: map[uint32]bool{}}
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func (s *fakeSystem) start(pid, ppid uint32, image string, at time.Duration) {
	s.procs[pid] = &fakeProc{entry: procEntry{PID: pid, PPID: ppid, Image: image}, created: t0.Add(at), private: uint64(pid) * 1000}
}

func (s *fakeSystem) exit(pid uint32, at time.Duration, code uint32) {
	s.procs[pid].exitedAt, s.procs[pid].code = t0.Add(at), code
}

// reap removes an exited process from the list, as the system does once
// no handle holds it.
func (s *fakeSystem) reap(pid uint32) { delete(s.procs, pid) }

func (s *fakeSystem) List() ([]procEntry, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []procEntry
	for _, p := range s.procs {
		if p.exitedAt.IsZero() {
			out = append(out, p.entry)
		}
	}
	return out, nil
}

func (s *fakeSystem) Open(pid uint32) (procHandle, error) {
	if s.denied[pid] {
		return nil, errors.New("access is denied")
	}
	p, ok := s.procs[pid]
	if !ok {
		return nil, errProcGone
	}
	s.open++
	return &fakeHandle{s: s, p: p}, nil
}

type fakeHandle struct {
	s      *fakeSystem
	p      *fakeProc
	closed bool
}

func (h *fakeHandle) Created() (time.Time, error) { return h.p.created, nil }
func (h *fakeHandle) Exited() (time.Time, uint32, bool, error) {
	return h.p.exitedAt, h.p.code, !h.p.exitedAt.IsZero(), nil
}
func (h *fakeHandle) Memory() (ProcessMemory, error) {
	return ProcessMemory{PrivateBytes: h.p.private, WorkingSet: h.p.private / 2}, nil
}
func (h *fakeHandle) Close() error {
	if h.closed {
		panic("closed twice")
	}
	h.closed = true
	h.s.open--
	return nil
}

// byPID indexes a sample's rows by PID and state.
func byPID(rows [][]string) map[string][]string {
	out := map[string][]string{}
	for _, r := range rows {
		out[r[0]+"/"+r[5]] = r
	}
	return out
}

func TestAgentsFollowDescendants(t *testing.T) {
	sys := newFakeSystem()
	sys.start(1, 0, "aibo.exe", 0)
	sys.start(50, 0, "other.exe", -time.Hour) // another app: never followed
	a := newAgents(sys)
	sys.start(10, 1, "claude.exe", time.Second)
	a.Register("claude", 10)
	sys.start(11, 10, "node.exe", 2*time.Second) // listed before... or after: either way
	sys.start(12, 11, "git.exe", 3*time.Second)
	sys.start(20, 1, "codex.exe", time.Second)
	a.Register("codex", 20)
	sys.start(51, 50, "claude.exe", 2*time.Second) // same name, other parent
	// aibo's own children that no adapter registered: a console host, git.
	sys.start(30, 1, "conhost.exe", time.Second)
	sys.start(31, 1, "git.exe", time.Second)
	sys.start(32, 30, "child.exe", 2*time.Second)
	rows := byPID(a.Rows())
	if len(rows) != 4 {
		t.Fatalf("rows %v", rows)
	}
	want := map[string][3]string{"10": {"10", "1", "claude"}, "11": {"10", "2", "claude"}, "12": {"10", "3", "claude"}, "20": {"20", "1", "codex"}}
	for pid, w := range want {
		r := rows[pid+"/running"]
		if r == nil || r[2] != w[0] || r[3] != w[1] || r[12] != w[2] || r[9] == "" || r[4] == "" {
			t.Errorf("pid %s: %q, want root %s depth %s agent %s", pid, r, w[0], w[1], w[2])
		}
	}
	if r := rows["10/running"]; r[1] != "1" || r[4] != "claude.exe" {
		t.Errorf("the registered process is not named from the list: %q", r)
	}
	if sys.open != 4 || a.Following() != 4 {
		t.Fatalf("%d open, %d followed", sys.open, a.Following())
	}

	// 11 exits: its last row says so, and it is let go of; 12 goes on.
	sys.exit(11, 5*time.Second, 3)
	rows = byPID(a.Rows())
	if r := rows["11/exited"]; r == nil || r[8] != "3" || r[7] == "" || r[9] != "" {
		t.Fatalf("exit row %q", r)
	}
	if rows["12/running"] == nil || a.Following() != 3 || sys.open != 3 {
		t.Fatalf("after 11 exits: %v, %d open", rows, sys.open)
	}
	a.Close()
	if sys.open != 0 {
		t.Fatalf("%d handles left after Close", sys.open)
	}
	// Registered after Close: ignored, nothing opened.
	sys.start(40, 1, "late.exe", 9*time.Second)
	a.Register("claude", 40)
	if sys.open != 0 || a.Following() != 0 {
		t.Fatalf("registered after Close: %d open", sys.open)
	}
}

// TestAgentsNoneRegistered is the fake Agent's case: aibo starts processes
// of its own, none an Agent's, and none is counted; nothing is listed.
func TestAgentsNoneRegistered(t *testing.T) {
	sys := newFakeSystem()
	sys.start(1, 0, "aibo.exe", 0)
	sys.start(30, 1, "conhost.exe", time.Second)
	sys.listErr = errors.New("listing is not wanted")
	a := newAgents(sys)
	for range 3 {
		if rows := a.Rows(); len(rows) != 0 {
			t.Fatalf("rows %q", rows)
		}
	}
	if sys.open != 0 {
		t.Fatalf("%d handles open", sys.open)
	}
}

func TestAgentsPIDReuse(t *testing.T) {
	sys := newFakeSystem()
	sys.start(1, 0, "aibo.exe", 0)
	a := newAgents(sys)

	// Agent 10 exits and is let go of; the system gives 10 to another
	// app's process, whose child must not count.
	sys.start(10, 1, "agent.exe", time.Second)
	a.Register("claude", 10)
	a.Rows()
	sys.exit(10, 2*time.Second, 0)
	a.Rows()
	sys.reap(10)
	sys.start(10, 99, "browser.exe", 3*time.Second)
	sys.start(30, 10, "renderer.exe", 4*time.Second)
	if rows := a.Rows(); len(rows) != 0 {
		t.Fatalf("a reused PID's child was followed: %q", rows)
	}

	// A process naming Agent 40 its parent but created before it: the
	// PPID is left over from an older process 40.
	sys.start(40, 1, "agent.exe", 5*time.Second)
	sys.start(43, 40, "older.exe", 4*time.Second)
	a.Register("claude", 40)
	if rows := byPID(a.Rows()); rows["43/running"] != nil || rows["40/running"] == nil {
		t.Fatalf("rows %v", rows)
	}

	// Agent 40's child created after 40 exited, in the same sample: not
	// its child, as the PID was reused in between.
	sys.exit(40, 6*time.Second, 0)
	sys.start(41, 40, "late.exe", 7*time.Second)
	sys.start(42, 40, "early.exe", 5500*time.Millisecond)
	rows := byPID(a.Rows())
	if rows["41/running"] != nil || rows["42/running"] == nil || rows["40/exited"] == nil {
		t.Fatalf("rows %v", rows)
	}
}

func TestAgentsMissed(t *testing.T) {
	sys := newFakeSystem()
	sys.start(1, 0, "aibo.exe", 0)
	a := newAgents(sys)
	// A registered Agent that cannot be opened, and one already gone.
	sys.start(10, 1, "admin.exe", time.Second)
	sys.denied[10] = true
	a.Register("claude", 10)
	a.Register("codex", 11)
	rows := byPID(a.Rows())
	if r := rows["10/denied"]; r == nil || r[11] == "" || r[12] != "claude" {
		t.Fatalf("denied: %v", rows)
	}
	if r := rows["11/gone"]; r == nil || r[12] != "codex" {
		t.Fatalf("gone: %v", rows)
	}
	// Reported once, not at every sample.
	if rows := a.Rows(); len(rows) != 0 {
		t.Fatalf("again: %q", rows)
	}

	// A descendant that cannot be opened is reported once, with its name.
	sys.start(20, 1, "agent.exe", time.Second)
	a.Register("claude", 20)
	sys.start(21, 20, "elevated.exe", 2*time.Second)
	sys.denied[21] = true
	rows = byPID(a.Rows())
	if r := rows["21/denied"]; r == nil || r[4] != "elevated.exe" || r[1] != "20" || r[12] != "claude" {
		t.Fatalf("denied descendant: %v", rows)
	}
	if rows := byPID(a.Rows()); rows["21/denied"] != nil {
		t.Fatalf("again: %v", rows)
	}

	// Listed, then gone before it was opened.
	gone := &goneSystem{fakeSystem: newFakeSystem()}
	gone.start(1, 0, "aibo.exe", 0)
	a = newAgents(gone)
	gone.start(30, 1, "agent.exe", time.Second)
	a.Register("claude", 30)
	gone.start(31, 30, "short.exe", 2*time.Second)
	gone.vanish = 31
	if r := byPID(a.Rows())["31/gone"]; r == nil {
		t.Fatal("a process gone before it was opened was not reported")
	}
}

// goneSystem lists a process it then cannot open.
type goneSystem struct {
	*fakeSystem
	vanish uint32
}

func (s *goneSystem) Open(pid uint32) (procHandle, error) {
	if pid == s.vanish {
		return nil, errProcGone
	}
	return s.fakeSystem.Open(pid)
}

func TestAgentsUnavailable(t *testing.T) {
	sys := newFakeSystem()
	sys.start(10, 1, "agent.exe", time.Second)
	sys.listErr = errors.New("no snapshot")
	a := newAgents(sys)
	a.Register("claude", 10)
	rows := byPID(a.Rows())
	r := rows["/unavailable"]
	if r == nil || r[11] == "" || rows["10/running"] == nil {
		t.Fatalf("rows %q", rows)
	}
	for _, r := range rows {
		if len(r) != len(agentColumns) {
			t.Fatalf("%d values for %d columns", len(r), len(agentColumns))
		}
	}
}
