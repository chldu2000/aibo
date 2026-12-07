package store_test

import (
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

func TestContextUsageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	open := func() *store.Store {
		t.Helper()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	check := func(st *store.Store, used, size int) {
		t.Helper()
		ss, err := st.Sessions()
		if err != nil || len(ss) != 1 || ss[0].ContextUsed != used || ss[0].ContextSize != size {
			t.Fatalf("sessions = %+v, error = %v, want usage %d / %d", ss, err, used, size)
		}
	}
	st := open()
	if err := st.AddWorkspace(model.Workspace{ID: "w", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(model.Session{ID: "s", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddNativeSession("s", "first", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetContextUsage("s", 42100, 200000); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st = open()
	check(st, 42100, 200000)
	if err := st.AddNativeSession("s", "second", time.Now()); err != nil {
		t.Fatal(err)
	}
	check(st, 0, 0)
}
