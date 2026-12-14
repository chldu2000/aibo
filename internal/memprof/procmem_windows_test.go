package memprof

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestProcessMemoryMatchesGetProcess reads this process as Get-Process
// does, just before and just after it, and logs the skew: the values must
// agree within what the process allocated in between.
func TestProcessMemoryMatchesGetProcess(t *testing.T) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("no powershell")
	}
	pid := os.Getpid()
	before, err := ReadProcessMemory(pid)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command",
		"$p = Get-Process -Id "+strconv.Itoa(pid)+"; \"$($p.PrivateMemorySize64) $($p.WorkingSet64)\"").Output()
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(t0)
	after, err := ReadProcessMemory(pid)
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		t.Fatalf("Get-Process said %q", out)
	}
	private, _ := strconv.ParseUint(f[0], 10, 64)
	ws, _ := strconv.ParseUint(f[1], 10, 64)
	t.Logf("Get-Process took %s: private %d (ours %d..%d), working set %d (ours %d..%d)", took.Round(time.Millisecond),
		private, before.PrivateBytes, after.PrivateBytes, ws, before.WorkingSet, after.WorkingSet)
	near := func(name string, v, a, b uint64) {
		lo, hi := min(a, b), max(a, b)
		slack := uint64(4 << 20) // what the test process may allocate or page in between
		if v+slack < lo || v > hi+slack {
			t.Errorf("%s: Get-Process %d, ours %d..%d", name, v, lo, hi)
		}
	}
	near("private bytes", private, before.PrivateBytes, after.PrivateBytes)
	near("working set", ws, before.WorkingSet, after.WorkingSet)
}

var procGetProcessHandleCount = kernel32.NewProc("GetProcessHandleCount")

// handleCount is how many handles this process has open.
func handleCount() (int, error) {
	var n uint32
	if r, _, err := procGetProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); r == 0 {
		return 0, err
	}
	return int(n), nil
}

// Reading a process many times leaves no handle open.
func TestProcessReadsReleaseHandles(t *testing.T) {
	read := func() {
		for range 50 {
			if _, err := ReadProcessMemory(os.Getpid()); err != nil {
				t.Fatal(err)
			}
		}
	}
	read() // the first calls load the DLL
	n0, err := handleCount()
	if err != nil {
		t.Fatal(err)
	}
	read()
	read()
	n1, _ := handleCount()
	if n1 > n0+5 {
		t.Fatalf("handles %d before, %d after 100 reads", n0, n1)
	}
}
