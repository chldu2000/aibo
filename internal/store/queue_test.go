package store_test

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

func queueStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func withSession(t *testing.T, st *store.Store) time.Time {
	t.Helper()
	now := time.UnixMilli(1_000_000)
	if err := st.AddWorkspace(model.Workspace{ID: "w", Path: "/p", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(model.Session{ID: "s", WorkspaceID: "w", Agent: "fake", CreatedAt: now, ActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	return now
}

func queueIDs(t *testing.T, st *store.Store) string {
	t.Helper()
	all, err := st.Queues()
	if err != nil {
		t.Fatal(err)
	}
	ids := ""
	for _, q := range all["s"] {
		ids += q.ID
	}
	return ids
}

// A database from before the queue (version 17) opens with none, and takes
// one.
func TestQueueUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 17); err != nil {
		t.Fatal(err)
	}
	st := queueStore(t, dir)
	defer st.Close()
	now := withSession(t, st)
	if got := queueIDs(t, st); got != "" {
		t.Errorf("queue = %q", got)
	}
	if err := st.AddQueued("s", model.Queued{ID: "a", Version: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if got := queueIDs(t, st); got != "a" {
		t.Errorf("queue = %q", got)
	}
}

// Queued messages keep their order, versions and all they carry across a
// restart; removing one takes its draft references along.
func TestQueueIsKept(t *testing.T) {
	dir := t.TempDir()
	st := queueStore(t, dir)
	now := withSession(t, st)
	for _, id := range []string{"r1", "r2"} {
		if err := st.AddReference(model.Reference{ID: id, SourceID: "x", TargetID: "s", State: model.Draft, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	a := model.Queued{ID: "a", Version: 1, Text: "one", Refs: []string{"r1", "r2"}, CreatedAt: now,
		Mentions:    []model.Mention{{Path: "/p/a.go", WorkspaceID: "w"}},
		Attachments: []model.Attachment{{Name: "x.png", File: "f.png", MIME: "image/png", Width: 1, Height: 2}}}
	for _, q := range []model.Queued{a, {ID: "b", Version: 1, Text: "two", CreatedAt: now}, {ID: "c", Version: 1, Text: "three", CreatedAt: now}} {
		if err := st.AddQueued("s", q); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SwapQueued(model.Queued{ID: "c", Version: 2}, model.Queued{ID: "b", Version: 2}); err != nil {
		t.Fatal(err)
	}
	a.Version, a.Text, a.Refs = 2, "edited", []string{"r2"}
	if err := st.UpdateQueued(a, []string{"r1"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st = queueStore(t, dir)
	defer st.Close()
	all, _ := st.Queues()
	if q := all["s"]; len(q) != 3 || !reflect.DeepEqual(q[0], a) || q[1].ID != "c" || q[1].Version != 2 || q[1].Text != "three" || q[2].ID != "b" {
		t.Fatalf("queue = %+v", q)
	}
	if rs, _ := st.References(); len(rs) != 1 || rs[0].ID != "r2" {
		t.Errorf("references = %+v", rs)
	}

	// All or none.
	if err := st.RemoveQueued(a, model.Queued{ID: "none"}); err == nil {
		t.Error("removed a message that is not there")
	}
	if got := queueIDs(t, st); got != "acb" {
		t.Errorf("queue = %q", got)
	}
	if err := st.RemoveQueued(a, model.Queued{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	if rs, _ := st.References(); len(rs) != 0 || queueIDs(t, st) != "c" {
		t.Errorf("references = %+v, queue = %q", rs, queueIDs(t, st))
	}
	if err := st.DeleteSession("s"); err != nil {
		t.Fatal(err)
	}
	if got := queueIDs(t, st); got != "" {
		t.Errorf("the queue outlived its session: %q", got)
	}
}

// A queue from before messages were steered (version 18) waits as it did.
func TestQueueStateUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := store.OpenVersion(dir, 18); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, created_at) VALUES ('w', '/p', 1)`,
		`INSERT INTO sessions (id, workspace_id, agent, model, created_at, active_at) VALUES ('s', 'w', 'fake', '', 1, 1)`,
		`INSERT INTO queue (id, session_id, position, version, text, detail, created_at) VALUES ('a', 's', 1, 3, 'one', '{}', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st := queueStore(t, dir)
	defer st.Close()
	all, err := st.Queues()
	if q := all["s"]; err != nil || len(q) != 1 || q[0].State != model.QueuedWaiting || q[0].Version != 3 || q[0].Text != "one" {
		t.Errorf("queue = %+v, %v", q, err)
	}
}

// What was being steered as aibo ended is unknown; the others stay as they
// are.
func TestLoseSteering(t *testing.T) {
	st := queueStore(t, t.TempDir())
	defer st.Close()
	now := withSession(t, st)
	for id, state := range map[string]model.QueuedState{"a": model.QueuedSteering, "b": model.QueuedWaiting, "c": model.QueuedNotSteered} {
		if err := st.AddQueued("s", model.Queued{ID: id, State: state, Version: 1, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.LoseSteering(); err != nil {
		t.Fatal(err)
	}
	all, _ := st.Queues()
	for _, q := range all["s"] {
		want, version := model.QueuedUnknown, 2
		if q.ID != "a" {
			want, version = map[string]model.QueuedState{"b": model.QueuedWaiting, "c": model.QueuedNotSteered}[q.ID], 1
		}
		if q.State != want || q.Version != version {
			t.Errorf("%s = %+v", q.ID, q)
		}
	}
}

// A message that joined a turn leaves the queue as it is recorded, or
// neither, and says so when read again.
func TestRecordSteered(t *testing.T) {
	st := queueStore(t, t.TempDir())
	defer st.Close()
	now := withSession(t, st)
	if err := st.AddQueued("s", model.Queued{ID: "a", State: model.QueuedSteering, Version: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	m := model.Message{Kind: model.UserMessage, State: model.Done, Text: "one", TurnID: "t", Steered: true, CreatedAt: now, FinishedAt: now}
	if _, err := st.RecordSteered("s", m, "none"); err == nil {
		t.Error("recorded a message that is not queued")
	}
	if ms, _ := st.Messages("s"); len(ms) != 0 || queueIDs(t, st) != "a" {
		t.Errorf("messages = %+v, queue = %q", ms, queueIDs(t, st))
	}
	if _, err := st.RecordSteered("s", m, "a"); err != nil {
		t.Fatal(err)
	}
	if ms, _ := st.Messages("s"); len(ms) != 1 || !ms[0].Steered || ms[0].TurnID != "t" || queueIDs(t, st) != "" {
		t.Errorf("messages = %+v, queue = %q", ms, queueIDs(t, st))
	}
	if _, err := st.RecordSteered("s", m, "a"); err == nil {
		t.Error("recorded the message twice")
	}
}

// A queued message is recorded and leaves the queue at once, or neither;
// it cannot be recorded twice.
func TestBeginQueuedTurnIsAllOrNothing(t *testing.T) {
	st := queueStore(t, t.TempDir())
	defer st.Close()
	now := withSession(t, st)
	if err := st.AddQueued("s", model.Queued{ID: "a", Version: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	begin := func(turn string, refs ...string) error {
		m := model.Message{Kind: model.UserMessage, State: model.Done, TurnID: turn, Refs: refs, CreatedAt: now}
		_, err := st.BeginQueuedTurn("s", model.Turn{ID: turn, StartedAt: now}, m, "a")
		return err
	}
	if err := begin("t1", "none"); err == nil {
		t.Error("recorded a reference that is no draft")
	}
	if ms, _ := st.Messages("s"); len(ms) != 0 || queueIDs(t, st) != "a" {
		t.Errorf("messages = %+v, queue = %q", ms, queueIDs(t, st))
	}
	if err := begin("t2"); err != nil {
		t.Fatal(err)
	}
	if err := begin("t3"); err == nil {
		t.Error("recorded the message twice")
	}
	turns, _ := st.Turns("s")
	if ms, _ := st.Messages("s"); len(ms) != 1 || len(turns) != 1 || queueIDs(t, st) != "" {
		t.Errorf("messages = %+v, turns = %+v, queue = %q", ms, turns, queueIDs(t, st))
	}
}
