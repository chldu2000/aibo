//go:build !windows

package memprof

func readProcessMemory(int) (ProcessMemory, error) { return ProcessMemory{}, ErrUnsupported }
