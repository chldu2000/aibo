package memprof

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Regions counts virtual address ranges. The three types partition committed
// ranges, not the process's private commit charge (e.g. copy-on-write pages).
type Regions struct {
	Committed, Reserved, Free uint64
	Private, Mapped, Image    uint64
}

// QueryRegions returns no partial totals if the process disappears or a
// query fails. The caller records the error alongside the phase instead.
func QueryRegions(pid uint32) (*Regions, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	var info struct {
		Arch, Page               uint32
		Min, Max, Mask           uintptr
		Count, Kind, Granularity uint32
		Level, Revision          uint16
	}
	windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemInfo").Call(uintptr(unsafe.Pointer(&info)))
	totals, err := walkRegions(info.Max, func(addr uintptr, b *windows.MemoryBasicInformation) error {
		return windows.VirtualQueryEx(h, addr, b, unsafe.Sizeof(*b))
	})
	if err != nil {
		return nil, err
	}
	state, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return nil, err
	}
	if state != uint32(windows.WAIT_TIMEOUT) {
		return nil, fmt.Errorf("process exited during region scan")
	}
	return totals, nil
}

func walkRegions(maxAddr uintptr, query func(uintptr, *windows.MemoryBasicInformation) error) (*Regions, error) {
	var r Regions
	for addr := uintptr(0); ; {
		var b windows.MemoryBasicInformation
		if err := query(addr, &b); err != nil {
			return nil, err
		}
		if b.BaseAddress != addr || b.RegionSize == 0 || b.RegionSize-1 > ^uintptr(0)-addr {
			return nil, fmt.Errorf("invalid or overlapping memory region")
		}
		n := uint64(b.RegionSize)
		switch b.State {
		case windows.MEM_COMMIT:
			r.Committed += n
			switch b.Type {
			case 0x20000:
				r.Private += n // MEM_PRIVATE
			case 0x40000:
				r.Mapped += n // MEM_MAPPED
			case 0x1000000:
				r.Image += n // MEM_IMAGE
			default:
				return nil, fmt.Errorf("unknown committed type %#x", b.Type)
			}
		case windows.MEM_RESERVE:
			r.Reserved += n
		case 0x10000:
			r.Free += n // MEM_FREE
		default:
			return nil, fmt.Errorf("unknown state %#x", b.State)
		}
		if b.RegionSize-1 >= maxAddr-addr {
			return &r, nil
		}
		addr += b.RegionSize
	}
}
