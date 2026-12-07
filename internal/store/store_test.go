package store_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/store"

	_ "modernc.org/sqlite"
)

// A database of an older schema is backed up before it is upgraded.
func TestBackupBeforeUpgrade(t *testing.T) {
	dir := t.TempDir()
	// A database one version back, with a workspace.
	if err := store.OpenVersion(dir, store.SchemaVersion()-1); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	db.Exec(`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`)
	if _, err := db.Exec(`INSERT INTO sessions (id, workspace_id, agent, created_at, active_at) VALUES ('s', 'w', 'codex', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var backups []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".bak") {
			backups = append(backups, e.Name())
		}
	}
	want := fmt.Sprintf("%s.v%d-", store.DBFile, store.SchemaVersion()-1)
	if len(backups) != 1 || !strings.HasPrefix(backups[0], want) {
		t.Fatalf("backups = %v, want one %s…", backups, want)
	}
	// The backup is the database as it was: its workspace, its version.
	old, _ := sql.Open("sqlite", "file:"+filepath.Join(dir, backups[0])+"?mode=ro")
	defer old.Close()
	var n, v int
	old.QueryRow(`SELECT count(*) FROM workspaces`).Scan(&n)
	old.QueryRow(`PRAGMA user_version`).Scan(&v)
	if n != 1 || v != store.SchemaVersion()-1 {
		t.Errorf("backup has %d workspaces at version %d", n, v)
	}
	if err := old.QueryRow(`SELECT count(*) FROM sessions WHERE id = 's'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("backup has %d matching sessions, error = %v", n, err)
	}
	// The upgraded one works.
	if _, err := st.Workspaces(); err != nil {
		t.Errorf("after the upgrade: %v", err)
	}
	if sessions, err := st.Sessions(); err != nil || len(sessions) != 1 || sessions[0].ID != "s" || sessions[0].CollaborationMode != "" ||
		sessions[0].ContextUsed != 0 || sessions[0].ContextSize != 0 {
		t.Errorf("upgraded sessions = %+v, error = %v", sessions, err)
	}

	// An up-to-date database is not backed up again.
	st.Close()
	st2, _ := store.Open(dir)
	st2.Close()
	entries, _ = os.ReadDir(dir)
	count := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".bak") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("%d backups after reopening", count)
	}
}

// The approval levels of sessions before ADR 0003 become each Agent's
// own modes; Codex's ask and edits were the same.
func TestLevelsBecomeModes(t *testing.T) {
	dir := t.TempDir()
	// Version 9 is the schema before the modes.
	if err := store.OpenVersion(dir, 9); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	db.Exec(`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`)
	for i, s := range []struct{ agent, level string }{
		{"claude", "ask"}, {"claude", "edits"}, {"claude", "auto"},
		{"codex", "ask"}, {"codex", "edits"}, {"codex", "auto"}, {"fake", "auto"},
	} {
		if _, err := db.Exec(`INSERT INTO sessions (id, workspace_id, agent, approval_level, created_at, active_at) VALUES (?, 'w', ?, ?, ?, ?)`,
			fmt.Sprint(i), s.agent, s.level, i, i); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	xs, err := st.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, x := range xs {
		got[x.ID] = x.Mode
	}
	want := map[string]string{"0": "default", "1": "acceptEdits", "2": "bypassPermissions",
		"3": "ask-for-approval", "4": "ask-for-approval", "5": "full-access", "6": "auto"}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("session %s: %q, want %q", id, got[id], w)
		}
	}
}

func TestWorkspacePositionUpgrade(t *testing.T) {
	dir := t.TempDir()
	// Version 11 has removed workspaces but no position column.
	if err := store.OpenVersion(dir, 11); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// The second row is older than the first. The last row shares the
	// first row's timestamp and was added later.
	if _, err := db.Exec(`INSERT INTO workspaces (id, path, created_at, removed) VALUES
		('b', '/b', 20, 0), ('a', '/a', 10, 0), ('c', '/c', 20, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	workspaces, err := st.Workspaces()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ws := range workspaces {
		ids = append(ids, ws.ID)
		if ws.Removed != (ws.ID == "c") {
			t.Errorf("workspace %s: removed = %t", ws.ID, ws.Removed)
		}
	}
	if want := []string{"c", "b", "a"}; !slices.Equal(ids, want) {
		t.Errorf("upgraded workspace order = %v, want %v", ids, want)
	}
}

func TestSessionPinUpgrade(t *testing.T) {
	dir := t.TempDir()
	// Version 12 has archived sessions but no pinned column.
	if err := store.OpenVersion(dir, 12); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0);
		INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, archived) VALUES
		('old', 'w', 'fake', 1, 1, 0), ('archived', 'w', 'fake', 2, 2, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sessions, err := st.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("upgraded sessions = %+v", sessions)
	}
	for _, x := range sessions {
		if x.Pinned || x.Archived != (x.ID == "archived") {
			t.Errorf("upgraded session %s: pinned = %t, archived = %t", x.ID, x.Pinned, x.Archived)
		}
	}
}

func TestSessionPinPositionUpgrade(t *testing.T) {
	dir := t.TempDir()
	// Version 13 has pins whose order still comes from activity.
	if err := store.OpenVersion(dir, 13); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/w', 0), ('x', '/x', 0);
		INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, pinned, archived) VALUES
		('a', 'w', 'fake', 1, 5, 1, 0),
		('b', 'w', 'fake', 2, 5, 1, 0),
		('c', 'w', 'fake', 3, 4, 1, 0),
		('d', 'w', 'fake', 4, 6, 0, 0),
		('e', 'w', 'fake', 5, 7, 0, 1),
		('f', 'x', 'fake', 6, 8, 1, 0)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sessions, err := st.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a": 2, "b": 1, "c": 3, "d": 0, "e": 0, "f": 1}
	for _, x := range sessions {
		position, ok := want[x.ID]
		if !ok || x.PinPosition != position || x.Pinned != (position > 0) || x.Archived != (x.ID == "e") {
			t.Errorf("upgraded session %s: position = %d (want %d), pinned = %t, archived = %t", x.ID, x.PinPosition, position, x.Pinned, x.Archived)
		}
		delete(want, x.ID)
	}
	if len(want) != 0 {
		t.Errorf("missing upgraded sessions: %v", want)
	}
}
