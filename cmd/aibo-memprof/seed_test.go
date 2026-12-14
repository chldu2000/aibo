package main

import (
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/workbench"
)

// The seeded data opens in the workbench as the scenarios expect, the same
// every time, and is never written over existing data.
func TestSeed(t *testing.T) {
	p := memprof.DefaultScenarioParams
	p.LongMessages, p.OpenSessions, p.OpenSessionMessages = 20, 3, 4
	dir := t.TempDir()
	if err := seed(dir, p); err != nil {
		t.Fatal(err)
	}
	if err := seed(dir, p); !errors.Is(err, errHasData) {
		t.Fatalf("seeding again: %v", err)
	}
	if string(memprof.SeedAgent) != string(fake.Kind) {
		t.Fatal("the seeded sessions are not the fake Agent's")
	}
	wb, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(fake.Demo)}, TrackMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	if n := len(wb.Sessions()); n != 1+3+1 {
		t.Fatalf("%d sessions", n)
	}
	msgs, err := wb.Messages(memprof.SeedLongID)
	if err != nil || len(msgs) != 20 {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
	if msgs[3].Text != memprof.SeedText(memprof.SeedLongID, 3, p.MessageBytes) || len(msgs[3].Text) != p.MessageBytes {
		t.Fatalf("message 3: %q", msgs[3].Text)
	}
	if s := wb.MemoryStats(); s.LoadedSessions != 1 || s.Messages != 20 || s.ContentBytes != int64(20*p.MessageBytes) {
		t.Fatalf("stats %+v", s)
	}
	if _, err := wb.Messages(memprof.SeedOpenID(2)); err != nil {
		t.Fatal(err)
	}
}
