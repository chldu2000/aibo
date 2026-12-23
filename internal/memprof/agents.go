package memprof

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// The states of an Agent process row (agents.csv).
const (
	ProcRunning = "running" // alive at the sample; memory is read
	ProcExited  = "exited"  // exited since the last sample: the last row of the process
	ProcDenied  = "denied"  // registered or seen, but could not be opened (permissions)
	ProcGone    = "gone"    // registered or seen, but exited before it could be opened: missed
)

// procEntry is a process in the system's list.
type procEntry struct {
	PID, PPID uint32
	Image     string // the executable's file name, never its command line
}

// procHandle is an open process. While it is open the system does not
// give its PID to another process.
type procHandle interface {
	Created() (time.Time, error)
	// Exited is the exit time and code, ok false while it runs.
	Exited() (at time.Time, code uint32, ok bool, err error)
	Memory() (ProcessMemory, error)
	Close() error
}

// procSystem lists and opens processes.
type procSystem interface {
	List() ([]procEntry, error)
	Open(pid uint32) (procHandle, error)
}

// errProcGone is what procSystem.Open returns for a process that exited.
var errProcGone = errors.New("the process exited")

// tracked is a process the tracker follows.
type tracked struct {
	h        procHandle
	pid      uint32
	ppid     uint32
	root     uint32 // the Agent's process, which an adapter registered
	agent    string // the Agent's kind
	depth    int    // 1 for the Agent, 2 for its children...
	image    string
	created  time.Time
	exitedAt time.Time
	exited   bool
}

// Agents follows the Agents' processes: those an adapter registers as it
// starts them (Register, wired to agent.ObserveProcesses), and what they
// start in turn. Nothing else the app starts is counted: not git, not a
// console host, not a probe that did not register. Descendants are found
// by ancestry, never by name, and adopted only if created after their
// parent and, when the parent exited, before that: a PID the system gave
// again to an unrelated process is not taken for the old one. Each
// followed process is kept open until it exits, which keeps its PID from
// being reused meanwhile, and then closed.
//
// A descendant that both starts and exits between two samples is never
// seen. A registered process that exits before it could be opened is
// reported "gone"; one that cannot be opened "denied"; the samples of
// this process go on either way.
type Agents struct {
	mu     sync.Mutex
	sys    procSystem
	closed bool
	procs  map[uint32]*tracked
	// missed are rows of registrations that could not be followed, for
	// the next sample.
	missed [][]string
	// failed are the PIDs listed but not opened, by PID, reported once.
	failed map[uint32]bool
}

// NewAgents makes a tracker with no Agent yet.
func NewAgents() *Agents { return newAgents(newProcSystem()) }

func newAgents(sys procSystem) *Agents {
	return &Agents{sys: sys, procs: map[uint32]*tracked{}, failed: map[uint32]bool{}}
}

var agentColumns = []Column{
	{Name: "pid", Unit: UnitID},
	{Name: "ppid", Unit: UnitID},
	{Name: "root_pid", Unit: UnitID},
	{Name: "depth", Unit: UnitCount},
	{Name: "image", Unit: UnitText},
	{Name: "state", Unit: UnitText},
	{Name: "created", Unit: UnitTime},
	{Name: "exited", Unit: UnitTime},
	{Name: "exit_code", Unit: UnitCount},
	{Name: "private_bytes", Unit: UnitBytes},
	{Name: "working_set_bytes", Unit: UnitBytes},
	{Name: "error", Unit: UnitText},
	{Name: "agent", Unit: UnitText},
}

// File is agents.csv.
func (a *Agents) File() string { return AgentsFile }

// Columns are a process's.
func (a *Agents) Columns() []Column { return agentColumns }

// Register follows pid as an Agent of kind, which an adapter has just
// started (and not yet waited for, so the PID still names it). It opens
// the process at once; a process it cannot open is reported at the next
// sample.
func (a *Agents) Register(kind string, pid int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || pid <= 0 {
		return
	}
	p := uint32(pid)
	if _, ok := a.procs[p]; ok {
		return
	}
	h, err := a.sys.Open(p)
	var born time.Time
	if err == nil {
		if born, err = h.Created(); err != nil {
			h.Close()
		}
	}
	if err != nil {
		a.missed = append(a.missed, missedRow(p, 0, "", kind, err))
		return
	}
	a.procs[p] = &tracked{h: h, pid: p, root: p, agent: kind, depth: 1, created: born}
}

func missedRow(pid, ppid uint32, image, kind string, err error) []string {
	state := ProcDenied
	if errors.Is(err, errProcGone) {
		state = ProcGone
	}
	parent := ""
	if ppid != 0 {
		parent = strconv.FormatUint(uint64(ppid), 10)
	}
	return []string{strconv.FormatUint(uint64(pid), 10), parent, "", "", image, state, "", "", "", "", "", err.Error(), kind}
}

// Rows looks for the Agents' new descendants, reads each followed
// process, and lets go of those that exited, each with a last row.
func (a *Agents) Rows() [][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	rows := a.missed
	a.missed = nil
	if len(a.procs) == 0 {
		return rows // no Agent: nothing to list
	}
	// Exits first, so that a process that exited adopts only the children
	// created before it did; it is let go of after.
	codes := map[uint32]uint32{}
	for pid, p := range a.procs {
		if at, code, ok, err := p.h.Exited(); err == nil && ok {
			p.exited, p.exitedAt = true, at
			codes[pid] = code
		}
	}
	list, err := a.sys.List()
	if err != nil {
		rows = append(rows, []string{"", "", "", "", "", "unavailable", "", "", "", "", "", "listing processes: " + err.Error(), ""})
	} else {
		rows = append(rows, a.adopt(list)...)
	}
	for _, p := range a.sorted() {
		if p.exited {
			rows = append(rows, a.row(p, ProcExited, nil, strconv.FormatUint(uint64(codes[p.pid]), 10)))
			p.h.Close()
			delete(a.procs, p.pid)
			continue
		}
		m, err := p.h.Memory()
		rows = append(rows, a.row(p, ProcRunning, &m, "", err))
	}
	return rows
}

// adopt follows the new descendants in list, names the registered
// processes, and reports the descendants it cannot follow.
func (a *Agents) adopt(list []procEntry) [][]string {
	var rows [][]string
	listed := map[uint32]bool{}
	for _, e := range list {
		listed[e.PID] = true
		if p, ok := a.procs[e.PID]; ok && p.depth == 1 && p.image == "" {
			p.ppid, p.image = e.PPID, e.Image
		}
	}
	for pid := range a.failed {
		if !listed[pid] {
			delete(a.failed, pid)
		}
	}
	// Until no more: a child can come before its parent in the list.
	for changed := true; changed; {
		changed = false
		for _, e := range list {
			if _, ok := a.procs[e.PID]; ok || a.failed[e.PID] {
				continue
			}
			parent, ok := a.procs[e.PPID]
			if !ok {
				continue
			}
			h, err := a.sys.Open(e.PID)
			var born time.Time
			if err == nil {
				born, err = h.Created()
				if err != nil {
					h.Close()
				}
			}
			if err != nil {
				a.failed[e.PID] = true
				rows = append(rows, missedRow(e.PID, e.PPID, e.Image, parent.agent, err))
				continue
			}
			// Created before its parent, or after the parent exited: the
			// PPID names a process that had the PID before, not this one's
			// parent.
			if born.Before(parent.created) || parent.exited && parent.exitedAt.Before(born) {
				h.Close()
				continue
			}
			a.procs[e.PID] = &tracked{h: h, pid: e.PID, ppid: e.PPID, root: parent.root, agent: parent.agent, depth: parent.depth + 1, image: e.Image, created: born}
			changed = true
		}
	}
	return rows
}

func (a *Agents) sorted() []*tracked {
	out := make([]*tracked, 0, len(a.procs))
	for _, p := range a.procs {
		out = append(out, p)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (out[j].root < out[j-1].root || out[j].root == out[j-1].root && out[j].pid < out[j-1].pid); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func (a *Agents) row(p *tracked, state string, m *ProcessMemory, code string, errs ...error) []string {
	ppid := ""
	if p.ppid != 0 {
		ppid = strconv.FormatUint(uint64(p.ppid), 10)
	}
	r := []string{strconv.FormatUint(uint64(p.pid), 10), ppid, strconv.FormatUint(uint64(p.root), 10),
		strconv.Itoa(p.depth), p.image, state, p.created.UTC().Format(time.RFC3339Nano), "", code, "", "", "", p.agent}
	if p.exited {
		r[7] = p.exitedAt.UTC().Format(time.RFC3339Nano)
	}
	for _, err := range errs {
		if err != nil {
			r[11] = err.Error()
			return r
		}
	}
	if m != nil {
		r[9], r[10] = strconv.FormatUint(m.PrivateBytes, 10), strconv.FormatUint(m.WorkingSet, 10)
	}
	return r
}

// Close lets go of every followed process; later registrations are
// ignored.
func (a *Agents) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for pid, p := range a.procs {
		p.h.Close()
		delete(a.procs, pid)
	}
}

// Following is how many processes are followed (held open) now.
func (a *Agents) Following() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.procs)
}

func (e procEntry) String() string { return fmt.Sprintf("%d<-%d %s", e.PID, e.PPID, e.Image) }
