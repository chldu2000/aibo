package memprof

import (
	"runtime"
	"strconv"
)

// GoRuntime is the Go runtime's view of memory, from runtime.MemStats,
// which stops the world for a few microseconds but never collects. All
// bytes are what the runtime counts, not what the system does (see
// docs/memory-profiling.md).
type GoRuntime struct{}

var goColumns = []Column{
	{Name: "go_heap_alloc_bytes", Unit: UnitBytes},    // live and not yet swept heap objects
	{Name: "go_heap_inuse_bytes", Unit: UnitBytes},    // heap spans with at least one object
	{Name: "go_heap_idle_bytes", Unit: UnitBytes},     // heap spans with none, released or not
	{Name: "go_heap_released_bytes", Unit: UnitBytes}, // idle spans returned to the system
	{Name: "go_sys_bytes", Unit: UnitBytes},           // all the runtime got from the system
	{Name: "go_stack_inuse_bytes", Unit: UnitBytes},   // goroutine stacks
	{Name: "go_num_gc", Unit: UnitCount},              // collections finished since start
	{Name: "go_goroutines", Unit: UnitCount},
}

// Columns are the runtime's metrics.
func (GoRuntime) Columns() []Column { return goColumns }

// Read reads them.
func (GoRuntime) Read(dst []string) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	vals := []uint64{m.HeapAlloc, m.HeapInuse, m.HeapIdle, m.HeapReleased, m.Sys, m.StackInuse, uint64(m.NumGC), uint64(runtime.NumGoroutine())}
	for i, v := range vals {
		dst[i] = strconv.FormatUint(v, 10)
	}
}

// FuncProbe is a Probe of a function, for metrics outside the package (the
// workbench's). Read fills dst as Probe.Read does.
type FuncProbe struct {
	Cols []Column
	Fn   func(dst []string)
}

// Columns are the probe's.
func (p FuncProbe) Columns() []Column { return p.Cols }

// Read calls Fn.
func (p FuncProbe) Read(dst []string) { p.Fn(dst) }
