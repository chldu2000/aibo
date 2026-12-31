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

// Sessions from before going back (version 20) went back nowhere, and their
// turns have no checkpoints. The database is backed up first.
func TestRollbackUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 20); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`,
		`INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, next_seq) VALUES ('s', 'w', 'claude', 0, 0, 2)`,
		`INSERT INTO native_sessions (session_id, idx, native_id, started_at) VALUES ('s', 0, 'n', 0)`,
		`INSERT INTO turns (id, session_id, started_at, ended_at, reason, native_session, boundary) VALUES ('t', 's', 0, 1, 'completed', 'n', 'b')`,
		`INSERT INTO markers (session_id, after_seq, kind, at) VALUES ('s', 1, 'reset', 0)`,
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
	if xs, err := st.Sessions(); err != nil || len(xs) != 1 || xs[0].NextFork != nil || xs[0].NativeID() != "n" {
		t.Errorf("sessions = %+v, %v", xs, err)
	}
	if ts, err := st.Turns("s"); err != nil || len(ts) != 1 || ts[0].Boundary != "b" || ts[0].Checkpoint != "" {
		t.Errorf("turns = %+v, %v", ts, err)
	}
	if ms, err := st.Markers("s"); err != nil || len(ms) != 1 || ms[0].Kind != model.Reset || ms[0].From != 0 {
		t.Errorf("markers = %+v, %v", ms, err)
	}
	if baks, _ := filepath.Glob(filepath.Join(dir, "*.v20-*.bak")); len(baks) != 1 {
		t.Errorf("backups: %v", baks)
	}
}

// Going back marks the session, and says where its next native session
// begins, until it has one.
func TestRollBack(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(1000)
	st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now})
	if err := st.CreateSession(model.Session{ID: "s", WorkspaceID: "w", Agent: "claude", CreatedAt: now, ActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	session := func() model.Session {
		t.Helper()
		xs, err := st.Sessions()
		if err != nil || len(xs) != 1 {
			t.Fatal(xs, err)
		}
		return xs[0]
	}
	st.AddNativeSession("s", "n", now)
	st.SetContextUsage("s", 10, 20)

	m := model.Marker{AfterSeq: 4, Kind: model.RolledBack, From: 3, At: now}
	if err := st.RollBack("s", m, false, nil); err != nil {
		t.Fatal(err)
	}
	if x := session(); x.NativeID() != "n" || x.ForkPoint() != nil || x.ContextUsed != 0 {
		t.Errorf("in place: %+v", x)
	}
	at := agent.ForkPoint{NativeID: "n", Boundary: "b"}
	if err := st.RollBack("s", m, true, &at); err != nil {
		t.Fatal(err)
	}
	if x := session(); x.NativeID() != "" || x.ForkPoint() == nil || *x.ForkPoint() != at {
		t.Errorf("anew: %+v", x)
	}
	if ms, _ := st.Markers("s"); len(ms) != 2 || ms[0] != m {
		t.Errorf("markers = %+v", ms)
	}
	st.AddNativeSession("s", "n2", now)
	st.AddNativeSession("s", "", now)
	if x := session(); x.ForkPoint() != nil {
		t.Errorf("after the fork began: %+v", x)
	}

	// The turn's first checkpoint holds, also when its message goes again.
	turn := model.Turn{ID: "t", StartedAt: now}
	st.BeginTurn("s", turn)
	st.SetCheckpoint("t", "n2", "one")
	st.BeginTurn("s", turn)
	st.SetCheckpoint("t", "n2", "two")
	if ts, _ := st.Turns("s"); len(ts) != 1 || ts[0].Checkpoint != "one" || ts[0].CheckpointSession != "n2" {
		t.Errorf("turns = %+v", ts)
	}
}
