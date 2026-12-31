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

// Sessions from before goals (version 21) have none. The database is backed
// up first.
func TestGoalUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 21); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`,
		`INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, next_seq) VALUES ('s', 'w', 'codex', 0, 0, 1)`,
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
	if xs, err := st.Sessions(); err != nil || len(xs) != 1 || xs[0].Goal != nil {
		t.Errorf("sessions = %+v, %v", xs, err)
	}
	if baks, _ := filepath.Glob(filepath.Join(dir, "*.v21-*.bak")); len(baks) != 1 {
		t.Errorf("backups: %v", baks)
	}
}

func TestSetGoal(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(1000)
	st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now})
	if err := st.CreateSession(model.Session{ID: "s", WorkspaceID: "w", Agent: "codex", CreatedAt: now, ActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []*agent.Goal{{Text: "g", Status: agent.GoalPaused, Checks: 2, Reason: "r"}, {Text: "g"}, nil} {
		if err := st.SetGoal("s", want); err != nil {
			t.Fatal(err)
		}
		xs, err := st.Sessions()
		if err != nil || len(xs) != 1 {
			t.Fatal(xs, err)
		}
		if got := xs[0].Goal; (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("goal = %+v, want %+v", got, want)
		}
	}
}
