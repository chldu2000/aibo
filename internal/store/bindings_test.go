package store_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// wantManaged checks that err names the session that has the native one.
func wantManaged(t *testing.T, err error, session string) {
	t.Helper()
	var managed *store.ManagedError
	if !errors.As(err, &managed) || managed.SessionID != session {
		t.Errorf("got %v, want the session %s", err, session)
	}
}

func mustBind(t *testing.T, st *store.Store, session, native string) {
	t.Helper()
	if err := st.AddNativeSession(session, native, importedAt); err != nil {
		t.Fatalf("binding %s to %q: %v", session, native, err)
	}
}

func mustCreate(t *testing.T, st *store.Store, x model.Session) {
	t.Helper()
	if err := st.CreateSession(x); err != nil {
		t.Fatal(err)
	}
}

// Imported first, a native session is given to no other session, also of
// another workspace, and the one refused stays as it was.
func TestBindAfterImport(t *testing.T) {
	st := importStore(t, t.TempDir())
	mustImport(t, st, newImport("i", "codex", "n"))
	mustCreate(t, st, own("s", "v", "codex"))
	mustBind(t, st, "s", "old")
	if err := st.SetContextUsage("s", 10, 20); err != nil {
		t.Fatal(err)
	}
	wantManaged(t, st.AddNativeSession("s", "n", importedAt), "i")
	if x := sessionOf(t, st, "s"); !slices.Equal(x.NativeIDs, []string{"old"}) || x.ContextUsed != 10 || x.ContextSize != 20 {
		t.Errorf("the refused session = %+v", x)
	}

	// Where it was to branch off after going back is kept as well.
	at := agent.ForkPoint{NativeID: "old", Boundary: "b"}
	if err := st.RollBack("s", model.Marker{Kind: model.RolledBack, At: importedAt}, true, &at); err != nil {
		t.Fatal(err)
	}
	wantManaged(t, st.AddNativeSession("s", "n", importedAt), "i")
	if x := sessionOf(t, st, "s"); x.ForkPoint() == nil || *x.ForkPoint() != at {
		t.Errorf("fork point = %+v", x.ForkPoint())
	}
	mustBind(t, st, "s", "forked")

	// With the import deleted, nobody has it.
	if err := st.DeleteSession("i"); err != nil {
		t.Fatal(err)
	}
	mustBind(t, st, "s", "n")
}

// Bound first, also by a session that left it since, it is not imported, nor
// given to another session.
func TestImportAfterBinding(t *testing.T) {
	st := importStore(t, t.TempDir())
	mustCreate(t, st, own("s", "v", "codex"))
	mustBind(t, st, "s", "n")
	mustBind(t, st, "s", "")
	mustBind(t, st, "s", "now")
	mustCreate(t, st, own("other", "w", "codex"))
	for _, native := range []string{"n", "now"} {
		wantManaged(t, st.ImportSession(newImport("i", "codex", native)), "s")
		wantManaged(t, st.AddNativeSession("other", native, importedAt), "s")
	}
	if xs, err := st.Sessions(); err != nil || len(xs) != 2 {
		t.Errorf("sessions = %+v, %v", xs, err)
	}
}

// What was allowed before stays so: a session goes back to a native session
// of its own, any number have none yet, equal IDs of different Agents prove
// nothing, and a snapshot has none.
func TestBindingsAllowed(t *testing.T) {
	st := importStore(t, t.TempDir())
	mustImport(t, st, newImport("i", "codex", "n"))
	for _, native := range []string{"", "n", "forked", "", "n"} {
		mustBind(t, st, "i", native)
	}
	mustCreate(t, st, own("s", "w", "codex"))
	mustBind(t, st, "s", "")
	mustBind(t, st, "s", "")
	mustCreate(t, st, own("acp", "w", "acp-one"))
	mustBind(t, st, "acp", "n")

	copied := newImport("copy", "codex", "copied")
	copied.Snapshot, copied.Session.ReadOnly = true, true
	mustImport(t, st, copied)
	mustBind(t, st, "s", "copied")
}

// Two from before this was checked keep the native session they share.
func TestBindingsSharedBefore(t *testing.T) {
	dir := t.TempDir()
	st := importStore(t, dir)
	for _, id := range []string{"a", "b"} {
		mustCreate(t, st, own(id, "w", "codex"))
		execDB(t, dir, `INSERT INTO native_sessions (session_id, idx, native_id, started_at) VALUES ('`+id+`', 0, 'n', 0)`)
	}
	for _, id := range []string{"a", "b"} {
		mustBind(t, st, id, "")
		mustBind(t, st, id, "n")
	}
}

// Agents known to share a store have one native session between them, in
// either order.
func TestBindingsInASharedStore(t *testing.T) {
	shared := func(id, native string) store.NewImport {
		n := newImport(id, "acp-one", native)
		n.Session.Import.Source.Store, n.SameStore = "threads", []agent.Kind{"codex"}
		return n
	}
	st := importStore(t, t.TempDir())
	mustCreate(t, st, own("s", "w", "codex"))
	mustCreate(t, st, own("else", "w", "acp-two"))

	mustImport(t, st, shared("i", "first"))
	wantManaged(t, st.AddNativeSession("s", "first", importedAt), "i")
	mustBind(t, st, "else", "first")

	mustBind(t, st, "s", "second")
	wantManaged(t, st.ImportSession(shared("j", "second")), "s")
	// Also where the imported session goes on later.
	wantManaged(t, st.AddNativeSession("i", "second", importedAt), "s")
}

// Of an import and a session's own start at the same time, from two
// processes, one gets the native session.
func TestConcurrentImportAndBinding(t *testing.T) {
	dir := t.TempDir()
	st, other := importStore(t, dir), openStore(t, dir)
	mustCreate(t, st, own("s", "w", "codex"))
	for _, native := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		var imported, bound error
		var wg sync.WaitGroup
		wg.Go(func() { imported = st.ImportSession(newImport("i-"+native, "codex", native)) })
		wg.Go(func() { bound = other.AddNativeSession("s", native, importedAt) })
		wg.Wait()
		switch {
		case imported == nil:
			wantManaged(t, bound, "i-"+native)
		case bound == nil:
			wantManaged(t, imported, "s")
		default:
			t.Errorf("neither got it: %v, %v", imported, bound)
		}
	}
}
