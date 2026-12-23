package memprof

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWalkRegions(t *testing.T) {
	regions := []windows.MemoryBasicInformation{
		{State: 0x10000, RegionSize: 10},
		{State: windows.MEM_RESERVE, RegionSize: 20},
		{State: windows.MEM_COMMIT, Type: 0x20000, RegionSize: 30},
		{State: windows.MEM_COMMIT, Type: 0x40000, RegionSize: 40},
		{State: windows.MEM_COMMIT, Type: 0x1000000, RegionSize: 50},
	}
	i := 0
	r, err := walkRegions(149, func(a uintptr, b *windows.MemoryBasicInformation) error {
		*b = regions[i]
		b.BaseAddress = a
		i++
		return nil
	})
	if err != nil || *r != (Regions{Free: 10, Reserved: 20, Committed: 120, Private: 30, Mapped: 40, Image: 50}) {
		t.Fatal(r, err)
	}
	for _, failure := range []string{"zero", "repeat", "denied", "overflow"} {
		t.Run(failure, func(t *testing.T) {
			r, err := walkRegions(100, func(a uintptr, b *windows.MemoryBasicInformation) error {
				*b = regions[0]
				if a != 0 {
					switch failure {
					case "zero":
						b.BaseAddress = a
						b.RegionSize = 0
					case "denied":
						return errors.New("denied")
					case "overflow":
						b.BaseAddress = a
						b.RegionSize = ^uintptr(0)
					}
				}
				return nil
			})
			if err == nil || r != nil {
				t.Fatal("accepted partial result", r)
			}
		})
	}
}

func TestQueryRegionsCommit(t *testing.T) {
	const size = 128 << 20
	pid := uint32(os.Getpid())
	before, err := QueryRegions(pid)
	if err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.VirtualAlloc(0, size, windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.VirtualFree(ptr, 0, windows.MEM_RELEASE)
	after, err := QueryRegions(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("private commit before %d after %d", before.Private, after.Private)
	if after.Private < before.Private+size-(8<<20) || after.Committed != after.Private+after.Image+after.Mapped {
		t.Fatal(before, after)
	}
	if r, err := QueryRegions(0); err == nil || r != nil {
		t.Fatal("invalid PID accepted")
	}
}
