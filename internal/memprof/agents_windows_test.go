package memprof

import (
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// countingSystem is the real system, counting the handles left open.
type countingSystem struct {
	procSystem
	open atomic.Int32
}

func (s *countingSystem) Open(pid uint32) (procHandle, error) {
	h, err := s.procSystem.Open(pid)
	if err != nil {
		return nil, err
	}
	s.open.Add(1)
	return &countingHandle{procHandle: h, s: s}, nil
}

type countingHandle struct {
	procHandle
	s *countingSystem
}

func (h *countingHandle) Close() error {
	h.s.open.Add(-1)
	return h.procHandle.Close()
}

// TestAgentsRealProcesses follows the children registered as Agents,
// started at once: one that exits, one that fails, one with a child of
// its own, one killed. A child not registered, with a child of its own,
// is never counted.
func TestAgentsRealProcesses(t *testing.T) {
	sys := &countingSystem{procSystem: newProcSystem()}
	a := newAgents(sys)
	defer a.Close()
	a.Rows()
	cmds := map[string]*exec.Cmd{
		"ok":     childCommand("sleep:1500"),
		"fails":  childCommand("exit:1000:3"),
		"spawns": childCommand("spawn:1500"),
		"killed": childCommand("hang"),
	}
	other := childCommand("spawn:1500") // not an Agent's
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer other.Wait()
	pids := map[int]string{}
	for name, c := range cmds {
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		pids[c.Process.Pid] = name
		a.Register("test", c.Process.Pid)
	}
	type seen struct {
		running, exited bool
		code, root      string
		depth           string
		private         int64
	}
	all := map[string]*seen{} // by PID
	sample := func() {
		for _, r := range a.Rows() {
			s := all[r[0]]
			if s == nil {
				s = &seen{}
				all[r[0]] = s
			}
			if r[0] == strconv.Itoa(other.Process.Pid) || r[12] != "test" {
				t.Errorf("an unregistered process counted: %q", r)
			}
			s.root, s.depth = r[2], r[3]
			switch r[5] {
			case ProcRunning:
				s.running = true
				if v, _ := strconv.ParseInt(r[9], 10, 64); v > s.private {
					s.private = v
				}
			case ProcExited:
				s.exited, s.code = true, r[8]
			default:
				t.Errorf("row %q", r)
			}
		}
	}
	for i := 0; i < 10; i++ {
		sample()
		time.Sleep(100 * time.Millisecond)
	}
	cmds["killed"].Process.Kill()
	for _, c := range cmds {
		c.Wait()
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.Following() > 0 && time.Now().Before(deadline) {
		sample()
		time.Sleep(100 * time.Millisecond)
	}
	if a.Following() != 0 {
		t.Fatalf("still following %d", a.Following())
	}
	wantCode := map[string]string{"ok": "0", "fails": "3", "spawns": "0", "killed": "1"}
	grandchildren := 0
	for pid, s := range all {
		n, _ := strconv.Atoi(pid)
		name, mine := pids[n]
		if !s.running || !s.exited || s.private < 4<<20 {
			t.Errorf("pid %s (%s): %+v", pid, name, *s)
		}
		if !mine {
			// The grandchild: its root is the spawning child.
			root, _ := strconv.Atoi(s.root)
			if pids[root] != "spawns" || s.depth != "2" {
				t.Errorf("unknown pid %s: %+v", pid, *s)
			}
			grandchildren++
			continue
		}
		if s.code != wantCode[name] || s.root != pid || s.depth != "1" {
			t.Errorf("%s: %+v", name, *s)
		}
	}
	if grandchildren != 1 || len(all) != 5 {
		t.Fatalf("saw %d processes, %d grandchildren", len(all), grandchildren)
	}
	// Every exited process was let go of, and sampling on keeps nothing
	// open.
	if n := sys.open.Load(); n != 0 {
		t.Errorf("%d process handles open after every process exited", n)
	}
	for range 50 {
		a.Rows()
	}
	if n := sys.open.Load(); n != 0 {
		t.Errorf("%d process handles open after 50 more samples", n)
	}
}
