package workbench_test

import (
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func TestContextUsage(t *testing.T) {
	dir := t.TempDir()
	sc := newScript()
	b := open(t, dir, sc.respond)
	defer b.Close()
	_, s := newSession(t, b)
	check := func(b *bench, used, size int) {
		t.Helper()
		b.waitFor(t, "context usage", func() bool {
			x, ok := b.Session(s.ID)
			return ok && x.ContextUsed == used && x.ContextSize == size
		})
	}
	if err := b.Send(s.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ContextUsage{Used: 42100})
	check(b, 42100, 0)
	sc.emit(agent.ContextUsage{Size: 200000})
	check(b, 42100, 200000)
	sc.emit(agent.Compacted{}, agent.ContextUsage{Used: 12000})
	check(b, 12000, 200000)
	sc.emit(agent.ContextReset{})
	check(b, 0, 0)
	sc.emit(agent.NativeSessionStarted{ID: "after-reset"}, agent.ContextUsage{Size: 100000})
	check(b, 0, 100000)
	sc.emit(agent.ContextUsage{Used: 5000})
	check(b, 5000, 100000)
	sc.emit(agent.NativeSessionStarted{ID: "after-reset"})
	sc.endTurn()
	b.idle(t, s.ID)
	check(b, 5000, 100000)
	b.Close()

	sc = newScript()
	b = open(t, dir, sc.respond)
	defer b.Close()
	check(b, 5000, 100000)
	if err := b.Send(s.ID, "again"); err != nil {
		t.Fatal(err)
	}
	sc.emit(agent.ContextReset{})
	sc.endTurn()
	b.idle(t, s.ID)
	check(b, 0, 0)
	b.Close()

	b = open(t, dir, nil)
	defer b.Close()
	check(b, 0, 0)
}
