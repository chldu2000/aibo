package codex

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// With the real codex (AIBO_CONTRACT=1): turn/steer naming a turn that does
// not run is refused, which aibo takes to mean that the input did not arrive.
// The adapter never names one knowingly, so the test changes what it
// believes. Nothing runs but a reply of one word.
//
//	AIBO_CONTRACT=1 go test ./internal/agent/codex -run ContractSteerStale -v
func TestContractSteerStaleTurn(t *testing.T) {
	if os.Getenv("AIBO_CONTRACT") != "1" {
		t.Skip("set AIBO_CONTRACT=1 to run against the real codex")
	}
	path, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("no codex on PATH")
	}
	n, err := New(path).Start(t.Context(), agent.StartOptions{Workspace: t.TempDir(), Mode: "read-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	s := n.(*session)
	if err := s.Send(t.Context(), agent.Turn{ID: "t_1", Text: "Do not use any tools. Reply with one word: ALPHA"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	real := s.turn
	if real != "" {
		s.turn = "01a1f700-0000-7000-8000-000000000000"
	}
	s.mu.Unlock()
	if real == "" {
		t.Fatal("the turn has no ID, or is over already")
	}
	err = s.Steer(t.Context(), agent.Turn{ID: "t_2", Text: "Reply with one word: PELICAN"})
	s.mu.Lock()
	s.turn = real
	s.mu.Unlock()
	t.Logf("Codex says: %v", err)
	if !agent.IsUndelivered(err) {
		t.Errorf("not known to be undelivered: %v", err)
	}
	guard := time.After(2 * time.Minute)
	for {
		select {
		case e, ok := <-s.Events():
			if !ok {
				t.Fatal("the session ended")
			}
			switch e := e.(type) {
			case agent.Delivered:
				if e.TurnID == "t_2" {
					t.Error("the input refused arrived")
				}
			case agent.TurnEnded:
				if e.Reason != agent.EndCompleted {
					t.Errorf("the turn ended as %+v", e)
				}
				return
			}
		case <-guard:
			t.Fatal("the turn did not end")
		}
	}
}
