package agent

import (
	"os"
	"os/exec"
	"testing"
)

func TestProcessStarted(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	// Not started, and no observer: nothing happens.
	ProcessStarted("x", cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	ProcessStarted("x", cmd) // no observer yet

	type seen struct {
		kind Kind
		pid  int
	}
	var got []seen
	ObserveProcesses(func(k Kind, pid int) { got = append(got, seen{k, pid}) })
	ProcessStarted("claude", cmd)
	ProcessStarted("codex", exec.Command("never-started"))
	ObserveProcesses(nil)
	ProcessStarted("claude", cmd)
	if len(got) != 1 || got[0] != (seen{"claude", cmd.Process.Pid}) {
		t.Fatalf("observed %+v", got)
	}
}
