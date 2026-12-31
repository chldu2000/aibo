package acp

import (
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// TestContractHistoryUnchanged loads a session of the user's twice, each in a
// new process, and compares its content, its place in the list, the sessions
// listed and the settings told. It sends no prompt. A program that passes,
// with a session that has tool calls, may be added to replayers.
//
// AIBO_HISTORY_COMMAND is the executable, run with "acp" (for the Cursor CLI
// on Windows, a version's node.exe, with AIBO_HISTORY_SCRIPT its index.js),
// AIBO_HISTORY_WORKSPACE and AIBO_HISTORY_SESSION the session. Use a copy of
// the Agent's data: whether loading leaves it alone is what is tested.
func TestContractHistoryUnchanged(t *testing.T) {
	workspace, id := os.Getenv("AIBO_HISTORY_WORKSPACE"), os.Getenv("AIBO_HISTORY_SESSION")
	if os.Getenv("AIBO_CONTRACT") != "1" || workspace == "" || id == "" {
		t.Skip("set AIBO_CONTRACT=1 and AIBO_HISTORY_COMMAND, _WORKSPACE and _SESSION")
	}
	path, err := exec.LookPath(os.Getenv("AIBO_HISTORY_COMMAND"))
	if err != nil {
		t.Fatal(err)
	}
	var pre []string
	if script := os.Getenv("AIBO_HISTORY_SCRIPT"); script != "" {
		pre = []string{script}
	}
	a := New("history", "History", "", []string{"acp"}, "")
	a.ConfigureCommand(path, pre, nil)

	// The program under test counts as known, for this test.
	s, can, err := a.connect(t.Context(), workspace, true)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	t.Logf("program %+v, list %v, load %v", can.program, can.list, can.load)
	if can.program.name == "" || !can.list || !can.load {
		t.Fatal("the program cannot be told, or does not list and load")
	}
	a.replays = []replayer{{program: can.program}}
	a.SetHistoryProgram(can.program.name)

	list := func() (out []agent.HistorySession) {
		q := agent.HistoryQuery{Workspace: workspace}
		for {
			page, err := a.ListHistory(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, page.Sessions...)
			if page.Next == "" {
				return out
			}
			q.Cursor = page.Next
		}
	}
	settings := func() (out any) {
		h, err := a.openHistory(t.Context(), workspace)
		if err != nil {
			t.Fatal(err)
		}
		defer h.close()
		params := object{"sessionId": id, "cwd": workspace, "mcpServers": []object{}}
		if err := h.request(maxRead, "session/load", params, func(raw json.RawMessage) error {
			return json.Unmarshal(raw, &out)
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	read := func() agent.HistoryResult {
		items := 0
		r, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: id, Workspace: workspace}, func(batch []agent.HistoryItem) error {
			items += len(batch)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d items", items)
		return r
	}

	before := list()
	first, set := read(), settings()
	second, setAgain := read(), settings()
	if !reflect.DeepEqual(first, second) {
		t.Errorf("the session read as %+v, then as %+v", first, second)
	}
	if !reflect.DeepEqual(set, setAgain) {
		t.Error("the settings changed")
	}
	if after := list(); !reflect.DeepEqual(before, after) {
		t.Errorf("the list changed from %d sessions to %d, or in what it tells", len(before), len(after))
	}
}
