package codex_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/codex"
)

// A thread of more turns than a page holds, with a tool call, is found by
// its workspace and read twice alike, IDs included. It logs how the IDs look
// and whether they were the same, which decides what StableID may say.
func TestContractHistory(t *testing.T) {
	path := contract(t)
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("the secret word is pelican\n"), 0o644)
	e := openEnv(t, t.TempDir(), path)
	defer e.Close()
	w, _ := e.AddWorkspace(ws)
	s, _ := e.NewSession(w.ID, codex.Kind, "")
	asks := []string{"Run `cat notes.txt` in the shell, then reply with only the secret word."}
	for _, n := range []string{"one", "two", "three", "four", "five"} {
		asks = append(asks, "Use no tools. Reply with only the word: "+n)
	}
	for _, ask := range asks {
		if err := e.Send(s.ID, ask); err != nil {
			t.Fatal(err)
		}
		e.idle(t, s.ID)
	}
	s, _ = e.Session(s.ID)
	e.Close()

	a := codex.New(path)
	if sup, err := a.HistorySupport(t.Context(), ws); err != nil || !sup.List || !sup.Read {
		t.Fatalf("support = %+v, %v", sup, err)
	}
	found := false
	for q := (agent.HistoryQuery{Workspace: ws}); ; {
		page, err := a.ListHistory(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range page.Sessions {
			found = found || h.ID == s.NativeID()
		}
		if q.Cursor = page.Next; q.Cursor == "" {
			break
		}
	}
	if !found {
		t.Error("the thread is not listed")
	}

	read := func() ([]agent.HistoryItem, agent.HistoryResult) {
		var items []agent.HistoryItem
		res, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: s.NativeID(), Workspace: ws}, func(b []agent.HistoryItem) error {
			items = append(items, b...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return items, res
	}
	items, res := read()
	var users []string
	output := ""
	for _, it := range items {
		t.Logf("%s id=%q turn=%q stable=%v", it.Kind, it.NativeID, it.TurnID, it.StableID)
		switch {
		case it.Kind == agent.HistoryUser:
			users = append(users, it.Text)
		case it.Result != nil:
			output += it.Result.Output
		case it.Gap != nil:
			t.Errorf("a gap: %+v", it.Gap)
		}
	}
	if !reflect.DeepEqual(users, asks) {
		t.Errorf("the user said %q", users)
	}
	if !strings.Contains(output, "pelican") {
		t.Errorf("the tools said %q", output)
	}
	again, res2 := read()
	if res.Version != res2.Version {
		t.Error("the version of an unchanged thread changed")
	}
	if !reflect.DeepEqual(items, again) {
		t.Error("a second reading differs")
	}
	if _, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: s.NativeID(), Workspace: t.TempDir()}, nil); err == nil {
		t.Error("read from another workspace")
	}
}
