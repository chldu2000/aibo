package memprof

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winSystem struct{}

func newProcSystem() procSystem { return winSystem{} }

// List takes a snapshot of the system's processes: IDs, parents, and
// executable names.
func (winSystem) List() ([]procEntry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []procEntry
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		out = append(out, procEntry{PID: e.ProcessID, PPID: e.ParentProcessID, Image: windows.UTF16ToString(e.ExeFile[:])})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return out, nil
}

func (winSystem) Open(pid uint32) (procHandle, error) {
	h, err := windows.OpenProcess(queryAccess, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil, fmt.Errorf("process %d: %w", pid, errProcGone)
		}
		return nil, fmt.Errorf("opening process %d: %w", pid, err)
	}
	return winProc{h}, nil
}

type winProc struct{ h windows.Handle }

func (p winProc) times() (created, exited time.Time, err error) {
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(p.h, &c, &e, &k, &u); err != nil {
		return time.Time{}, time.Time{}, err
	}
	return time.Unix(0, c.Nanoseconds()), time.Unix(0, e.Nanoseconds()), nil
}

func (p winProc) Created() (time.Time, error) {
	c, _, err := p.times()
	return c, err
}

func (p winProc) Exited() (time.Time, uint32, bool, error) {
	ev, err := windows.WaitForSingleObject(p.h, 0)
	if err != nil {
		return time.Time{}, 0, false, err
	}
	if ev != windows.WAIT_OBJECT_0 {
		return time.Time{}, 0, false, nil
	}
	_, at, err := p.times()
	if err != nil {
		return time.Time{}, 0, false, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(p.h, &code); err != nil {
		return time.Time{}, 0, false, err
	}
	return at, code, true, nil
}

func (p winProc) Memory() (ProcessMemory, error) { return memoryOf(p.h) }

func (p winProc) Close() error { return windows.CloseHandle(p.h) }
