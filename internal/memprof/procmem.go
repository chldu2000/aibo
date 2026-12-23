package memprof

import (
	"errors"
	"strconv"
)

// ProcessMemory is what the system says a process uses.
//
// PrivateBytes is the process's commit charge: memory only it can use,
// whether in RAM or the page file (Task Manager's "Commit size", Get-Process
// PrivateMemorySize64). WorkingSet is what of the process is in RAM now,
// shared pages included (Get-Process WorkingSet64): the system trims it
// under pressure, so it can fall while PrivateBytes holds.
type ProcessMemory struct {
	PrivateBytes uint64
	WorkingSet   uint64
}

// ErrUnsupported is returned where the system's view of processes is not
// read: only Windows has it.
var ErrUnsupported = errors.New("memprof: process memory is read on Windows only")

// ReadProcessMemory reads a process's memory by its ID. It opens and
// closes the process each time.
func ReadProcessMemory(pid int) (ProcessMemory, error) { return readProcessMemory(pid) }

// Process is the system's view of one process: this one, usually. A value
// it cannot read is left empty, and proc_error says why.
type Process struct{ PID int }

var processColumns = []Column{
	{Name: "proc_pid", Unit: UnitID},
	{Name: "proc_private_bytes", Unit: UnitBytes},
	{Name: "proc_working_set_bytes", Unit: UnitBytes},
	{Name: "proc_error", Unit: UnitText},
}

// Columns are the process's.
func (Process) Columns() []Column { return processColumns }

// Read reads the process's memory.
func (p Process) Read(dst []string) {
	dst[0] = strconv.Itoa(p.PID)
	m, err := ReadProcessMemory(p.PID)
	if err != nil {
		dst[3] = err.Error()
		return
	}
	dst[1] = strconv.FormatUint(m.PrivateBytes, 10)
	dst[2] = strconv.FormatUint(m.WorkingSet, 10)
}
