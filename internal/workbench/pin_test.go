package workbench_test

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestPinnedSessionOrderAndPersistence(t *testing.T) {
	dir := t.TempDir()
	var seconds atomic.Int64
	now := func() time.Time { return time.Unix(seconds.Add(1), 0) }
	sc := newScript()
	b := open(t, dir, sc.respond, now)
	defer b.Close()
	ws, oldest := newSession(t, b)
	create := func() string {
		t.Helper()
		x, err := b.NewSession(ws.ID, fake.Kind, "")
		if err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	second, third, newest := create(), create(), create()
	assertOrder := func(b *bench, want ...string) {
		t.Helper()
		var got []string
		for _, x := range b.Sessions() {
			got = append(got, x.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("session order = %v, want %v", got, want)
		}
	}
	setPinned := func(id string, pin bool) {
		t.Helper()
		if err := b.SetPinned(id, pin); err != nil {
			t.Fatal(err)
		}
	}

	assertOrder(b, newest, third, second, oldest.ID)
	changed := false
	stop := b.Subscribe(func(c workbench.Change) {
		x, ok := b.Session(c.SessionID)
		changed = c.SessionID == oldest.ID && ok && x.Pinned
	})
	setPinned(oldest.ID, true)
	stop()
	if !changed {
		t.Fatal("pinning did not notify with the updated session")
	}
	assertOrder(b, oldest.ID, newest, third, second)
	converse(t, b, sc, third, "hello", "hi")
	assertOrder(b, oldest.ID, third, newest, second)

	setPinned(second, true)
	assertOrder(b, oldest.ID, second, third, newest)
	setPinned(second, false)
	assertOrder(b, oldest.ID, third, newest, second)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := open(t, dir, nil, now)
	defer reopened.Close()
	assertOrder(reopened, oldest.ID, third, newest, second)
	if x, ok := reopened.Session(oldest.ID); !ok || !x.Pinned {
		t.Fatalf("reopened oldest session = %+v", x)
	}
	if err := reopened.SetArchived(oldest.ID, true); err != nil {
		t.Fatal(err)
	}
	if x, ok := reopened.Session(oldest.ID); !ok || !x.Archived || x.Pinned {
		t.Fatalf("archived session = %+v", x)
	}
	if err := reopened.SetPinned(oldest.ID, true); !errors.Is(err, workbench.ErrSessionArchived) {
		t.Fatalf("pinning an archived session = %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	restored := open(t, dir, nil, now)
	defer restored.Close()
	if x, ok := restored.Session(oldest.ID); !ok || !x.Archived || x.Pinned {
		t.Fatalf("reopened archived session = %+v", x)
	}
	if err := restored.SetArchived(oldest.ID, false); err != nil {
		t.Fatal(err)
	}
	if x, ok := restored.Session(oldest.ID); !ok || x.Archived || x.Pinned {
		t.Fatalf("unarchived session = %+v", x)
	}
	assertOrder(restored, third, newest, second, oldest.ID)
}

func TestMovePinnedSession(t *testing.T) {
	dir := t.TempDir()
	var seconds atomic.Int64
	now := func() time.Time { return time.Unix(seconds.Add(1), 0) }
	sc := newScript()
	b := open(t, dir, sc.respond, now)
	defer b.Close()
	ws, a := newSession(t, b)
	other, otherPin := newSession(t, b)
	create := func() string {
		t.Helper()
		x, err := b.NewSession(ws.ID, fake.Kind, "")
		if err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	bID, c, d, e, archived := create(), create(), create(), create(), create()
	if err := b.SetArchived(archived, true); err != nil {
		t.Fatal(err)
	}
	pin := func(id string, pinned bool) {
		t.Helper()
		if err := b.SetPinned(id, pinned); err != nil {
			t.Fatal(err)
		}
	}
	order := func(b *bench) []string {
		var ids []string
		for _, x := range b.Sessions() {
			if x.WorkspaceID == ws.ID && !x.Archived {
				ids = append(ids, x.ID)
			}
		}
		return ids
	}
	assertOrder := func(b *bench, want ...string) {
		t.Helper()
		if got := order(b); !slices.Equal(got, want) {
			t.Fatalf("session order = %v, want %v", got, want)
		}
	}
	for _, id := range []string{a.ID, otherPin.ID, bID, c} {
		pin(id, true)
	}
	pin(a.ID, true) // Repeating the same pin does not move it.
	assertOrder(b, a.ID, bID, c, e, d)

	var notified []string
	stop := b.Subscribe(func(workbench.Change) { notified = order(b) })
	if err := b.MoveSession(c, a.ID); err != nil {
		t.Fatal(err)
	}
	stop()
	want := []string{c, a.ID, bID, e, d}
	if !slices.Equal(notified, want) {
		t.Fatalf("notified order = %v, want %v", notified, want)
	}
	for _, tc := range []struct {
		id, before string
		want       error
	}{
		{c, c, nil},
		{c, a.ID, nil},
		{d, c, workbench.ErrInvalidSessionMove},
		{c, d, workbench.ErrInvalidSessionMove},
		{c, archived, workbench.ErrInvalidSessionMove},
		{archived, "", workbench.ErrInvalidSessionMove},
		{c, otherPin.ID, workbench.ErrInvalidSessionMove},
		{otherPin.ID, c, workbench.ErrInvalidSessionMove},
		{"missing", c, workbench.ErrNoSuchSession},
		{c, "missing", workbench.ErrNoSuchSession},
	} {
		if err := b.MoveSession(tc.id, tc.before); !errors.Is(err, tc.want) {
			t.Errorf("MoveSession(%q, %q) = %v, want %v", tc.id, tc.before, err, tc.want)
		}
	}
	assertOrder(b, want...)
	otherSession, ok := b.Session(otherPin.ID)
	if !ok || otherSession.WorkspaceID != other.ID || otherSession.PinPosition != 1 {
		t.Fatalf("pin in the other workspace = %+v", otherSession)
	}

	converse(t, b, sc, bID, "pinned turn", "done")
	assertOrder(b, want...)
	converse(t, b, sc, d, "unpinned turn", "done")
	assertOrder(b, c, a.ID, bID, d, e)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open(t, dir, nil, now)
	defer reopened.Close()
	assertOrder(reopened, c, a.ID, bID, d, e)
	if err := reopened.MoveSession(c, ""); err != nil {
		t.Fatal(err)
	}
	assertOrder(reopened, a.ID, bID, c, d, e)
	if err := reopened.SetPinned(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := reopened.SetPinned(a.ID, true); err != nil {
		t.Fatal(err)
	}
	assertOrder(reopened, bID, c, a.ID, d, e)
}
