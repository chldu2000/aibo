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
	assertOrder(b, second, oldest.ID, third, newest)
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
