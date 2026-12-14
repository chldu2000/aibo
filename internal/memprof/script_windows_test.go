package memprof

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// runState is the script's run.json.
type runState struct {
	RunID            string `json:"run_id"`
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	PID              int    `json:"pid"`
	Phases           int    `json:"phases"`
	Snapshots        int    `json:"snapshots"`
	SnapshotFailures int    `json:"snapshot_failures"`
	RequestsFailed   int    `json:"requests_failed"`
	Archive          string `json:"archive"`
}

// noOutputKept checks that the app's output is in no file of the run but
// the failure log, and that the archive holds no log.
func noOutputKept(t *testing.T, dir string, st runState) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".exe") || filepath.Base(filepath.Dir(p)) == "logs" {
			return err
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), fakeOutput) {
			t.Errorf("%s holds the app's output", p)
		}
		return nil
	})
	if files := archived(t, dir, st); strings.Contains(files, ".log") || strings.Contains(files, "logs") {
		t.Errorf("logs archived: %s", files)
	}
}

// script runs scripts/memprof.ps1 with this test binary as the app
// (fakeApp, in mode), and returns its output, exit code, run directory
// and run.json.
func script(t *testing.T, mode string, args ...string) (string, int, string, runState) {
	t.Helper()
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("no powershell")
	}
	exe, _ := os.Executable()
	path, _ := filepath.Abs("../../scripts/memprof.ps1")
	out := t.TempDir()
	cmd := exec.Command(ps, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path,
		"-Exe", exe, "-NoReport", "-OutDir", out, "-Interval", "200ms"}, args...)...)
	cmd.Env = append(os.Environ(), fakeAppEnv+"="+mode)
	b, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	dirs, _ := os.ReadDir(out)
	if len(dirs) != 1 {
		t.Fatalf("%d run directories; output:\n%s", len(dirs), b)
	}
	dir := filepath.Join(out, dirs[0].Name())
	var st runState
	if data, err := os.ReadFile(filepath.Join(dir, "run.json")); err != nil || json.Unmarshal(data, &st) != nil {
		t.Fatalf("run.json: %v; output:\n%s", err, b)
	}
	return string(b), code, dir, st
}

// archived lists the zip's files.
func archived(t *testing.T, dir string, st runState) string {
	t.Helper()
	z, err := zip.OpenReader(filepath.Join(dir, st.Archive))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	return strings.Join(names, " ")
}

func gone(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == windows.WAIT_OBJECT_0
}

func TestScriptRun(t *testing.T) {
	out, code, dir, st := script(t, "child", "-Name", "normal", "-Commands", "phase open,snapshot a,snapshot-gc b,wait 0.5,quit")
	if code != 0 || st.Status != "complete" || st.Phases != 1 || st.Snapshots != 2 || !strings.HasSuffix(dir, "-normal") {
		t.Fatalf("exit %d, %+v\n%s", code, st, out)
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Meta.RunID != st.RunID || r.Meta.Status != StatusComplete || len(r.Snapshots) != 2 || !r.Snapshots[1].GC || len(r.Phases) != 3 {
		t.Fatalf("meta %+v, snapshots %+v, phases %+v", r.Meta, r.Snapshots, r.Phases)
	}
	if r.Meta.Sampling.IntervalMS != 200 || r.Meta.Extra["app"] != "fake" {
		t.Fatalf("config %+v", r.Meta)
	}
	files := archived(t, dir, st)
	for _, want := range []string{"meta.json", "samples.csv", "phases.csv", "agents.csv", "run.json", "001-a.pb.gz", "002-b.json"} {
		if !strings.Contains(files, want) {
			t.Errorf("archive lacks %s: %s", want, files)
		}
	}
	if !gone(st.PID) {
		t.Error("the app still runs")
	}
	// Only the child registered as an Agent's is in agents.csv.
	if r.Agents == nil || len(r.Agents.Rows) == 0 {
		t.Fatal("no Agent rows")
	}
	pids := map[string]bool{}
	for i := range r.Agents.Rows {
		pids[r.Agents.Get(i, "pid")] = true
		if r.Agents.Get(i, "agent") != "fake" || r.Agents.Get(i, "depth") != "1" {
			t.Errorf("row %q", r.Agents.Rows[i])
		}
	}
	if len(pids) != 1 {
		t.Errorf("%d processes counted as Agents: %v", len(pids), pids)
	}
	if _, err := os.Stat(filepath.Join(dir, "logs")); err == nil {
		t.Error("a complete run kept a log")
	}
	noOutputKept(t, dir, st)
}

// The counts come from the timeline, which the app marks by itself in
// scenario runs.
func TestScriptSelfMarked(t *testing.T) {
	out, code, dir, st := script(t, "selfmark", "-Commands", "wait 1,quit")
	if code != 0 || st.Status != "complete" || st.Phases != 2 || st.Snapshots != 2 || st.SnapshotFailures != 0 {
		t.Fatalf("exit %d, %+v\n%s", code, st, out)
	}
	noOutputKept(t, dir, st)
}

func TestScriptPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	out, code, dir, st := script(t, "1", "-Port", port, "-Commands", "quit")
	if code == 0 || st.Status != "failed" || !strings.Contains(st.Reason, "in use") || st.PID != 0 {
		t.Fatalf("exit %d, %+v\n%s", code, st, out)
	}
	if _, err := os.Stat(filepath.Join(dir, MetaFile)); err == nil {
		t.Fatal("an app was started")
	}
}

func TestScriptSnapshotFails(t *testing.T) {
	out, code, dir, st := script(t, "snapfail", "-Commands", "snapshot x,phase after,quit")
	if code != 0 || st.SnapshotFailures != 1 || st.RequestsFailed != 1 || st.Snapshots != 0 || st.Phases != 1 || !strings.Contains(out, "snapshot failed") {
		t.Fatalf("exit %d, %+v\n%s", code, st, out)
	}
	r, _ := LoadRun(dir)
	if len(r.Phases) != 2 || r.Phases[0].Kind != PhaseFail {
		t.Fatalf("phases %+v", r.Phases)
	}
}

// Interrupted, it stops its app, keeps what was sampled, and says the run
// is incomplete.
func TestScriptInterrupted(t *testing.T) {
	out, code, dir, st := script(t, "child", "-Commands", "phase a,wait 0.5,interrupt,phase never")
	if code == 0 || st.Status != "incomplete" || st.Reason != "interrupted" || st.Archive == "" {
		t.Fatalf("exit %d, %+v\n%s", code, st, out)
	}
	if !gone(st.PID) {
		t.Fatal("the app still runs")
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Phases) != 1 || len(r.Samples.Rows) < 3 {
		t.Fatalf("%d phases, %d samples", len(r.Phases), len(r.Samples.Rows))
	}
	if !strings.Contains(archived(t, dir, st), "samples.csv") {
		t.Fatal("not archived")
	}
	// Not complete: stderr is kept to tell why, but not archived.
	if b, err := os.ReadFile(filepath.Join(dir, "logs", "aibo.stderr.log")); err != nil || !strings.Contains(string(b), fakeOutput) {
		t.Errorf("stderr log: %v %q", err, b)
	}
	noOutputKept(t, dir, st)
}
