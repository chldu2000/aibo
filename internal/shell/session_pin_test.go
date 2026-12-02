package shell_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func TestSidebarPinnedSession(t *testing.T) {
	start := time.Now()
	var seconds atomic.Int64
	wb, err := workbench.Open(workbench.Options{
		DataDir: t.TempDir(),
		Agents:  []agent.Agent{fake.New(nil)},
		Now:     func() time.Time { return start.Add(time.Duration(seconds.Add(1)) * time.Second) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	ws, err := wb.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	var ids []string
	for i := 1; i <= 12; i++ {
		x, err := wb.NewSession(ws.ID, fake.Kind, "")
		if err != nil {
			t.Fatal(err)
		}
		title := fmt.Sprintf("session %02d", i)
		if err := wb.Rename(x.ID, title); err != nil {
			t.Fatal(err)
		}
		titles = append(titles, title)
		ids = append(ids, x.ID)
	}

	sh := shell.New(wb, shell.Options{})
	defer sh.Close()
	tt := ui.NewTester(sh.View, 1100, 1000)
	frame(tt)
	sidebarRow := func(label string) (ui.Rect, bool) {
		r, ok := tt.Find(label)
		return r, ok && r.X < 260
	}
	moreLabel := func(n int) string {
		return locales.ShowMoreSessions(n) + " · " + filepath.Base(ws.Path)
	}
	expectMore := func(n int) {
		t.Helper()
		if _, ok := tt.Find(moreLabel(n)); !ok {
			t.Fatalf("missing %q: %q", moreLabel(n), tt.Texts())
		}
	}
	choose := func(label string) {
		t.Helper()
		if err := tt.ChooseMenuItem(label); err != nil {
			t.Fatal(err)
		}
		frame(tt)
	}
	oldest, newest := titles[0], titles[len(titles)-1]
	expectMore(4)
	if _, shown := sidebarRow(oldest); shown {
		t.Fatal("the oldest session is visible before expanding")
	}

	// Open the oldest session so its row remains available in the short list.
	click(t, tt, moreLabel(4))
	click(t, tt, oldest)
	click(t, tt, locales.ShowFewerSessions()+" · "+filepath.Base(ws.Path))
	expectMore(3)
	if err := tt.RightClick(oldest); err != nil {
		t.Fatal(err)
	}
	choose(locales.PinSession())
	expectMore(3)

	// The pin keeps the row visible even after it stops being current.
	click(t, tt, newest)
	pinRow, ok := sidebarRow(oldest)
	if !ok {
		t.Fatal("the pinned session disappeared")
	}
	for _, title := range titles[4:] {
		if row, ok := sidebarRow(title); !ok || row.Y <= pinRow.Y {
			t.Errorf("session %q is missing or is above the pin", title)
		}
	}
	expectMore(3)
	pinLabel := locales.PinnedSession(oldest)
	if pin, ok := sidebarRow(pinLabel); !ok || pin.Y < pinRow.Y || pin.Y >= pinRow.Y+pinRow.H {
		t.Errorf("missing pin marker beside %q", oldest)
	}

	reopened := shell.New(wb, shell.Options{})
	defer reopened.Close()
	other := ui.NewTester(reopened.View, 1100, 1000)
	frame(other)
	click(t, other, locales.SessionMore())
	if menu := other.Menu(); !slices.Contains(menu, locales.PinSession()) {
		t.Fatalf("a new shell should open the most recent session, menu = %v", menu)
	}

	click(t, tt, oldest)
	click(t, tt, locales.SessionMore())
	choose(locales.UnpinSession())
	click(t, tt, newest)
	expectMore(4)
	if _, shown := sidebarRow(oldest); shown {
		t.Error("the unpinned session is still visible")
	}
	if _, shown := sidebarRow(pinLabel); shown {
		t.Error("the marker is still visible after unpinning")
	}

	for _, id := range ids[:9] {
		if err := wb.SetPinned(id, true); err != nil {
			t.Fatal(err)
		}
	}
	frame(tt)
	for _, title := range titles {
		if _, shown := sidebarRow(title); !shown {
			t.Errorf("session %q should fit alongside nine pins", title)
		}
	}
	for n := 1; n <= len(titles); n++ {
		if _, ok := tt.Find(moreLabel(n)); ok {
			t.Errorf("found %q with all sessions visible", moreLabel(n))
		}
	}
}
