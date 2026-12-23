package memprof

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeAppEnv makes the test binary an app being profiled, as cmd/aibo
// wires it: "1" runs until asked to quit; "snapfail" cannot write
// snapshots; "child" starts a child process too, registered as an Agent's,
// and one not; "selfmark" marks phases and takes snapshots by itself, as
// the scenarios do. Each writes fakeOutput to stdout and stderr.
const fakeAppEnv = "AIBO_MEMPROF_FAKEAPP"

// fakeOutput is what the fake app writes, which a run must not keep.
const fakeOutput = "fake-app-private-output"

func fakeApp() int {
	fmt.Println(fakeOutput)
	fmt.Fprintln(os.Stderr, fakeOutput)
	quit := make(chan struct{})
	s, err := Launch(LaunchOptions{Listen: true, Quit: func() { close(quit) }, Extra: map[string]string{"app": "fake"},
		OnError: func(err error) { fmt.Fprintln(os.Stderr, err) }})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	switch os.Getenv(fakeAppEnv) {
	case "snapfail":
		os.WriteFile(filepath.Join(s.Sampler.Dir(), SnapshotsDir), nil, 0o644)
	case "child":
		c := childCommand("sleep:60000")
		if c.Start() == nil {
			s.Agents.Register("fake", c.Process.Pid)
			defer c.Process.Kill()
		}
		other := childCommand("sleep:60000")
		if other.Start() == nil {
			defer other.Process.Kill()
		}
	case "selfmark":
		s.Sampler.Mark(PhaseStart, "stage", "")
		TakeSnapshot(s.Sampler, "first", false, s.Build)
		s.Sampler.Mark(PhaseEnd, "stage", "")
		s.Sampler.Mark(PhaseMark, "moment", "")
		TakeSnapshot(s.Sampler, "second", true, s.Build)
	}
	select {
	case <-quit:
	case <-time.After(2 * time.Minute):
	}
	if err := s.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func launch(t *testing.T, env map[string]string) *Session {
	t.Helper()
	s, err := Launch(LaunchOptions{Getenv: func(k string) string { return env[k] }, Listen: true, Quit: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	return s
}

// post sends a control request.
func post(t *testing.T, url string, header bool) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, nil)
	if header {
		req.Header.Set(ControlHeader, "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServer(t *testing.T) {
	dir := t.TempDir()
	s := launch(t, map[string]string{EnvDir: dir, EnvAddr: "127.0.0.1:0", EnvRun: "srv"})
	var ep Endpoint
	b, err := os.ReadFile(filepath.Join(dir, EndpointFile))
	if err == nil {
		err = json.Unmarshal(b, &ep)
	}
	if err != nil || ep.RunID != "srv" || ep.Addr != s.Server.Addr() || ep.PID != os.Getpid() {
		t.Fatalf("endpoint %+v, %v", ep, err)
	}
	base := "http://" + ep.Addr
	var info Info
	if b, err := get(t.Context(), http.DefaultClient, base+"/memprof/info"); err != nil || json.Unmarshal(b, &info) != nil || info.RunID != "srv" {
		t.Fatalf("info %s, %v", b, err)
	}
	heap, err := get(t.Context(), http.DefaultClient, base+"/debug/pprof/heap?gc=1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseProfile(heap); err != nil {
		t.Fatal(err)
	}
	if _, err := get(t.Context(), http.DefaultClient, base+"/debug/pprof/nothing"); err == nil {
		t.Error("an unknown profile was served")
	}

	if code, _ := post(t, base+"/memprof/phase?name=a", false); code != http.StatusForbidden {
		t.Errorf("without the header: %d", code)
	}
	// A page that rebinds a domain to 127.0.0.1 sends its own Host.
	req, _ := http.NewRequest(http.MethodGet, base+"/memprof/info", nil)
	req.Host = "evil.example:" + strings.Split(ep.Addr, ":")[1]
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host: %v %v", resp, err)
	}
	code, body := post(t, base+"/memprof/phase?name=open%20%3Cb%3E", true)
	var p Phase
	if json.Unmarshal([]byte(body), &p); code != http.StatusOK || p.Name != "open <b>" || p.SampleSeq != 1 {
		t.Errorf("phase: %d %s", code, body)
	}
	if code, _ := post(t, base+"/memprof/phase", true); code != http.StatusBadRequest {
		t.Errorf("phase without a name: %d", code)
	}
	for _, gc := range []string{"1", "0"} {
		if code, body := post(t, base+"/memprof/snapshot?name=same&gc="+gc, true); code != http.StatusOK {
			t.Fatalf("snapshot: %d %s", code, body)
		}
	}
	if code, _ := post(t, base+"/memprof/quit", true); code != http.StatusOK {
		t.Errorf("quit: %d", code)
	}
	s.Stop()
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Snapshots) != 2 || r.Snapshots[0].File != "001-same.pb.gz" || r.Snapshots[1].File != "002-same.pb.gz" || !r.Snapshots[0].GC || r.Snapshots[1].GC {
		t.Fatalf("snapshots %+v", r.Snapshots)
	}
	kinds := ""
	for _, p := range r.Phases {
		kinds += p.Kind + " "
	}
	if kinds != "mark snapshot snapshot " {
		t.Fatalf("phases %q", kinds)
	}
	if r.Meta.Status != StatusComplete || r.Agents == nil {
		t.Fatalf("meta %+v, agents %v", r.Meta, r.Agents)
	}
}

func TestSnapshotFailureIsMarked(t *testing.T) {
	dir := t.TempDir()
	s := launch(t, map[string]string{EnvDir: dir, EnvAddr: "127.0.0.1:0"})
	os.WriteFile(filepath.Join(dir, SnapshotsDir), nil, 0o644) // a file where the directory goes
	code, body := post(t, "http://"+s.Server.Addr()+"/memprof/snapshot?name=x", true)
	if code != http.StatusInternalServerError {
		t.Fatalf("%d %s", code, body)
	}
	s.Stop()
	r, _ := LoadRun(dir)
	if len(r.Phases) != 1 || r.Phases[0].Kind != PhaseFail || r.Phases[0].Detail == "" {
		t.Fatalf("phases %+v", r.Phases)
	}
}

func TestPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := t.TempDir()
	_, err = Launch(LaunchOptions{Listen: true, Getenv: func(k string) string {
		return map[string]string{EnvDir: dir, EnvAddr: ln.Addr().String()}[k]
	}})
	if err == nil || !strings.Contains(err.Error(), "another instance") {
		t.Fatalf("Launch on a port in use: %v", err)
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status() == "incomplete" || len(r.Phases) != 1 || r.Phases[0].Name != "listen" {
		t.Fatalf("status %s, phases %+v", r.Status(), r.Phases)
	}
	if _, err := os.Stat(filepath.Join(dir, EndpointFile)); err == nil {
		t.Fatal("endpoint.json names the other instance's port")
	}
}

func TestListenerLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.10:0", "example.com:80", "nonsense"} {
		if _, err := Listen(ServerOptions{Addr: addr}); !errors.Is(err, ErrNotLoopback) {
			t.Errorf("%q: %v", addr, err)
		}
	}
	env := map[string]string{EnvDir: t.TempDir(), EnvAddr: "127.0.0.1:0"}
	if _, err := Launch(LaunchOptions{Getenv: func(k string) string { return env[k] }}); !errors.Is(err, ErrNoListener) {
		t.Errorf("a build without the listener: %v", err)
	}
	if s, err := Launch(LaunchOptions{Getenv: func(string) string { return "" }, Listen: true}); s != nil || err != nil {
		t.Errorf("no environment: %v %v", s, err)
	}
}
