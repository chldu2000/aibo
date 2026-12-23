package agent

import (
	"os/exec"
	"sync/atomic"
)

// processObserver is told of every Agent process an adapter starts; nil
// (the default) tells no one.
var processObserver atomic.Pointer[func(Kind, int)]

// ObserveProcesses tells fn, from the adapters' goroutines, the PID of
// each Agent process an adapter starts, right after it starts and before
// it is waited for (so the PID still names it). The memory profiler uses
// it to know which processes are Agents. fn must be quick; nil stops.
func ObserveProcesses(fn func(kind Kind, pid int)) {
	if fn == nil {
		processObserver.Store(nil)
		return
	}
	processObserver.Store(&fn)
}

// ProcessStarted tells the observer, if any, that cmd started as kind's
// process. Without an observer it costs one atomic load.
func ProcessStarted(kind Kind, cmd *exec.Cmd) {
	if fn := processObserver.Load(); fn != nil && cmd.Process != nil {
		(*fn)(kind, cmd.Process.Pid)
	}
}
