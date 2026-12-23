package memprof

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
)

// memoryCountersEx is PROCESS_MEMORY_COUNTERS_EX.
type memoryCountersEx struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
	privateUsage               uintptr
}

// queryAccess is what reading a process needs: its memory and times, and
// waiting for it to exit.
const queryAccess = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE

func readProcessMemory(pid int) (ProcessMemory, error) {
	h, err := windows.OpenProcess(queryAccess, false, uint32(pid))
	if err != nil {
		return ProcessMemory{}, fmt.Errorf("opening process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	return memoryOf(h)
}

func memoryOf(h windows.Handle) (ProcessMemory, error) {
	var c memoryCountersEx
	c.cb = uint32(unsafe.Sizeof(c))
	if r, _, err := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb)); r == 0 {
		return ProcessMemory{}, fmt.Errorf("GetProcessMemoryInfo: %w", err)
	}
	return ProcessMemory{PrivateBytes: uint64(c.privateUsage), WorkingSet: uint64(c.workingSetSize)}, nil
}
