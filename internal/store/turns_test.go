package store_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// Messages from before turns were kept (version 16) read as they were,
// naming no turn; a turn that takes them up takes only those from its user
// message on.
func TestTurnsUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 16); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`,
		`INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, next_seq) VALUES ('s', 'w', 'codex', 0, 0, 5)`,
		`INSERT INTO messages (session_id, seq, kind, state, text, created_at) VALUES
			('s', 1, 'user', 'done', 'one', 0), ('s', 2, 'reply', 'done', 'two', 0),
			('s', 3, 'user', 'done', 'three', 0), ('s', 4, 'reply', 'done', 'four', 0)`,
		`INSERT INTO markers (session_id, after_seq, kind, took_ms, stopped, at) VALUES ('s', 2, 'turn_ended', 5000, 1, 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.EndLostTurns(time.Now()); err != nil {
		t.Fatal(err)
	}
	ms, err := st.Messages("s")
	if err != nil || len(ms) != 4 {
		t.Fatalf("messages = %+v, %v", ms, err)
	}
	for i, text := range []string{"one", "two", "three", "four"} {
		if m := ms[i]; m.Text != text || m.TurnID != "" || m.Delivery != model.NotTracked || m.DeliveryBy != "" {
			t.Errorf("message %d = %+v", i, m)
		}
	}
	if turns, err := st.Turns("s"); err != nil || len(turns) != 0 {
		t.Errorf("turns = %+v, %v", turns, err)
	}
	if mk, err := st.Markers("s"); err != nil || len(mk) != 1 || mk[0].Took != 5*time.Second || !mk[0].Stopped {
		t.Errorf("markers = %+v, %v", mk, err)
	}

	if err := st.AdoptTurn("s", model.Turn{ID: "t", StartedAt: time.Now()}, 3); err != nil {
		t.Fatal(err)
	}
	ms, _ = st.Messages("s")
	if ms[1].TurnID != "" || ms[2].TurnID != "t" || ms[3].TurnID != "t" {
		t.Errorf("adopted: %q %q %q", ms[1].TurnID, ms[2].TurnID, ms[3].TurnID)
	}
}

// What a crash left: the turn running ends for a reason unknown, and so
// is its message's delivery, unless the Agent had confirmed it. A turn
// that had ended keeps what it had.
func TestEndLostTurns(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(1_000_000)
	st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now})
	want := map[string]model.DeliveryState{
		"ended": model.Submitted, "submitting": model.DeliveryUnknown, "submitted": model.DeliveryUnknown, "accepted": model.Accepted,
	}
	had := map[string]model.DeliveryState{
		"ended": model.Submitted, "submitting": model.Submitting, "submitted": model.Submitted, "accepted": model.Accepted,
	}
	for id, d := range had {
		st.CreateSession(model.Session{ID: id, WorkspaceID: "w", Agent: "fake", CreatedAt: now, ActiveAt: now})
		turn := model.Turn{ID: "t_" + id, StartedAt: now}
		if _, err := st.BeginTurnWith(id, turn, model.Message{Kind: model.UserMessage, State: model.Done, TurnID: turn.ID, Delivery: d, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if id == "ended" {
			turn.EndedAt, turn.Reason, turn.Native = now, agent.EndCompleted, "end_turn"
			if err := st.EndTurn(turn); err != nil {
				t.Fatal(err)
			}
		}
	}
	later := now.Add(time.Hour)
	if err := st.EndLostTurns(later); err != nil {
		t.Fatal(err)
	}
	for id, d := range want {
		ms, _ := st.Messages(id)
		turns, _ := st.Turns(id)
		if len(ms) != 1 || len(turns) != 1 {
			t.Fatalf("%s: %+v, %+v", id, ms, turns)
		}
		if ms[0].Delivery != d {
			t.Errorf("%s: delivery = %q, want %q", id, ms[0].Delivery, d)
		}
		if turn := turns[0]; id == "ended" {
			if !turn.Succeeded() || turn.Native != "end_turn" || !turn.EndedAt.Equal(now) {
				t.Errorf("the ended turn = %+v", turn)
			}
		} else if turn.Succeeded() || turn.Reason != agent.EndUnknown || !turn.EndedAt.Equal(later) {
			t.Errorf("%s: turn = %+v", id, turn)
		}
	}
}

// A message whose references cannot be delivered leaves no turn behind.
func TestBeginTurnWithIsAllOrNothing(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now})
	st.CreateSession(model.Session{ID: "s", WorkspaceID: "w", Agent: "fake", CreatedAt: now, ActiveAt: now})
	m := model.Message{Kind: model.UserMessage, State: model.Done, TurnID: "t", Refs: []string{"none"}, CreatedAt: now}
	if _, err := st.BeginTurnWith("s", model.Turn{ID: "t", StartedAt: now}, m); err == nil {
		t.Fatal("recorded a message with a reference that is no draft")
	}
	ms, _ := st.Messages("s")
	if turns, _ := st.Turns("s"); len(ms) != 0 || len(turns) != 0 {
		t.Errorf("left %+v, %+v", ms, turns)
	}
}
