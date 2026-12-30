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

// Sessions from before forks (version 19) are nobody's fork, and listed;
// their turns end nowhere a fork could begin.
func TestForksUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 19); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 0)`,
		`INSERT INTO sessions (id, workspace_id, agent, created_at, active_at, next_seq) VALUES ('s', 'w', 'codex', 0, 0, 2)`,
		`INSERT INTO turns (id, session_id, native_id, started_at, ended_at, reason) VALUES ('t', 's', 'n', 0, 1, 'completed')`,
		`INSERT INTO session_refs (id, source_id, source_title, source_agent, source_workspace, from_seq, to_seq, count, target_id, brief, state, created_at)
			VALUES ('r', 's', '', 'codex', '/p', 1, 1, 1, 's', 'brief', 'draft', 0)`,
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
	if xs, err := st.Sessions(); err != nil || len(xs) != 1 || xs[0].Origin != nil || xs[0].Temporary || xs[0].ReadOnly {
		t.Errorf("sessions = %+v, %v", xs, err)
	}
	if ts, err := st.Turns("s"); err != nil || len(ts) != 1 || ts[0].NativeID != "n" || ts[0].Boundary != "" || ts[0].NativeSession != "" {
		t.Errorf("turns = %+v, %v", ts, err)
	}
	if rs, err := st.References(); err != nil || len(rs) != 1 || rs[0].OriginID != "" || rs[0].Name() != "r" {
		t.Errorf("references = %+v, %v", rs, err)
	}
}

// A fork is kept whole or not at all, numbered on from its history.
func TestCreateFork(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(1000)
	if err := st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	x := model.Session{ID: "f", WorkspaceID: "w", Agent: "codex", CreatedAt: now, ActiveAt: now, ReadDirs: []string{"/q"},
		Origin: &model.Origin{Kind: model.Forked, SessionID: "gone", Seq: 2, NativeID: "n", Boundary: "b"}}
	h := store.History{
		Messages: []model.Message{
			{Seq: 1, Kind: model.UserMessage, State: model.Done, Text: "one", TurnID: "t", Delivery: model.Accepted, CreatedAt: now},
			{Seq: 2, Kind: model.AgentReply, State: model.Done, Text: "two", TurnID: "t", CreatedAt: now, FinishedAt: now},
		},
		Turns:   []model.Turn{{ID: "t", StartedAt: now, EndedAt: now, Reason: agent.EndCompleted, NativeSession: "n", Boundary: "b"}},
		Markers: []model.Marker{{AfterSeq: 2, Kind: model.TurnEnded, At: now}},
		Refs:    []model.Reference{{ID: "r2", OriginID: "r", SourceID: "o", TargetID: "f", State: model.Delivered, MessageSeq: 1, CreatedAt: now}},
	}
	if err := st.CreateFork(x, h); err != nil {
		t.Fatal(err)
	}
	ms, err := st.Messages("f")
	if err != nil || len(ms) != 2 || ms[1].Text != "two" || len(ms[0].Refs) != 1 || ms[0].Refs[0] != "r2" || ms[0].Delivery != model.Accepted {
		t.Errorf("messages = %+v, %v", ms, err)
	}
	if ts, _ := st.Turns("f"); len(ts) != 1 || !ts[0].Succeeded() || ts[0].Boundary != "b" || ts[0].NativeSession != "n" {
		t.Errorf("turns = %+v", ts)
	}
	if xs, _ := st.Sessions(); len(xs) != 1 || xs[0].Origin == nil || *xs[0].Origin != *x.Origin || len(xs[0].ReadDirs) != 1 {
		t.Errorf("sessions = %+v", xs)
	}
	if seq, err := st.AppendMessage("f", model.Message{Kind: model.UserMessage, State: model.Done, CreatedAt: now}); err != nil || seq != 3 {
		t.Errorf("the next message is #%d, %v", seq, err)
	}
	// A turn begun again ends somewhere else.
	if err := st.BeginTurn("f", model.Turn{ID: "t", StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := st.Turns("f"); ts[0].Boundary != "" || ts[0].NativeSession != "" {
		t.Errorf("begun again: %+v", ts[0])
	}

	x.ID, h.Turns = "g", nil // its reference is kept already: nothing is
	if err := st.CreateFork(x, h); err == nil {
		t.Error("a reference twice is no error")
	}
	if xs, _ := st.Sessions(); len(xs) != 1 {
		t.Errorf("%d sessions after a failure", len(xs))
	}
}
