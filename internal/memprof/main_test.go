package memprof

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// childEnv makes the test binary a controllable child process instead:
// "sleep:<ms>", "exit:<ms>:<code>", "spawn:<ms>" (starts a grandchild that
// sleeps as long, then sleeps), or "hang". See also fakeAppEnv.
const childEnv = "AIBO_MEMPROF_CHILD"

func TestMain(m *testing.M) {
	if mode := os.Getenv(childEnv); mode != "" {
		child(mode)
		return
	}
	if os.Getenv(fakeAppEnv) != "" {
		os.Exit(fakeApp())
	}
	os.Exit(m.Run())
}

func child(mode string) {
	f := strings.Split(mode, ":")
	ms := func(i int) time.Duration {
		n, _ := strconv.Atoi(f[i])
		return time.Duration(n) * time.Millisecond
	}
	// Some memory of its own to read.
	buf := make([]byte, 8<<20)
	for i := range buf {
		buf[i] = byte(i)
	}
	switch f[0] {
	case "sleep":
		time.Sleep(ms(1))
	case "exit":
		time.Sleep(ms(1))
		code, _ := strconv.Atoi(f[2])
		os.Exit(code)
	case "spawn":
		c := childCommand("sleep:" + f[1])
		if err := c.Start(); err != nil {
			os.Exit(9)
		}
		time.Sleep(ms(1))
		c.Wait()
	case "hang":
		time.Sleep(time.Hour)
	}
	_ = buf[len(buf)-1]
}

// childCommand starts the test binary as a child process of mode.
func childCommand(mode string) *exec.Cmd {
	exe, _ := os.Executable()
	c := exec.Command(exe, "-test.run=^$")
	c.Env = append(os.Environ(), childEnv+"="+mode)
	return c
}
