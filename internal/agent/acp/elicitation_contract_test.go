package acp

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// TestContractOpenCodeFormHandshake compares initialize with and without
// client form support. This sends no prompts and requires no model quota.
func TestContractOpenCodeFormHandshake(t *testing.T) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against OpenCode")
	}
	path, err := exec.LookPath("opencode")
	if err != nil {
		t.Skip("OpenCode is not installed")
	}
	b, err := os.ReadFile("testdata/opencode-2.4.2-form-initialize.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	dir := t.TempDir()
	a := New("opencode", "OpenCode", "", []string{"acp"}, "")
	a.Configure(path, []string{"XDG_DATA_HOME=" + filepath.Join(dir, "data"), "XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache")})
	var results []any
	for _, i := range []int{0, 2} {
		var frame struct {
			Params object
		}
		if err := json.Unmarshal(lines[i], &frame); err != nil {
			t.Fatal(err)
		}
		s, err := a.launch(dir)
		if err != nil {
			t.Fatal(err)
		}
		var result any
		err = s.call(t.Context(), "initialize", frame.Params, func(raw json.RawMessage) error {
			return json.Unmarshal(raw, &result)
		})
		s.Close()
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	if !reflect.DeepEqual(results[0], results[1]) {
		t.Fatalf("form capability changed OpenCode's initialize response: %v vs %v", results[0], results[1])
	}
	var captured struct {
		Result any
	}
	if err := json.Unmarshal(lines[3], &captured); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(results[1], captured.Result) {
		t.Fatalf("OpenCode's initialize response changed since the 2.4.2 capture: %v", results[1])
	}
}
