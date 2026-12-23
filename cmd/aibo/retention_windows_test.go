//go:build memprof

package main

import (
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestRetentionFixture(t *testing.T) {
	t.Setenv("AIBO_MEMPROF_SESSIONS", "")
	dir := t.TempDir()
	if err := seedRetention(dir); err != nil {
		t.Fatal(err)
	}
	if seedRetention(dir) == nil {
		t.Fatal("overwrote fixture")
	}
	wb, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(fake.Demo)}, TrackMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	empty, err := wb.Messages(emptyID)
	if err != nil || len(empty) != 0 {
		t.Fatal("expected empty session", err)
	}
	ms, err := wb.Messages(longID)
	if err != nil || len(ms) != 1 || ms[0].Text != strings.Repeat("x", responseSize) {
		t.Fatal("wrong reply", err)
	}
	if stats := wb.MemoryStats(); stats.LoadedSessions != 2 || stats.ContentBytes != responseSize {
		t.Fatal(stats)
	}
}

func TestRetentionDistinctSessions(t *testing.T) {
	t.Setenv("AIBO_MEMPROF_SESSIONS", "10")
	dir := t.TempDir()
	if err := seedRetention(dir); err != nil {
		t.Fatal(err)
	}
	wb, err := workbench.Open(workbench.Options{DataDir: dir, Agents: []agent.Agent{fake.New(fake.Demo)}, TrackMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	seen := map[string]bool{}
	for i := 1; i <= 10; i++ {
		id, body := retentionReply(i)
		ms, err := wb.Messages(id)
		if err != nil || len(ms) != 1 || ms[0].Text != body || len(body) != responseSize || seen[body] {
			t.Fatalf("invalid or duplicate reply for %s: %v", id, err)
		}
		seen[body] = true
	}
	if ms, err := wb.Messages(emptyID); err != nil || len(ms) != 0 {
		t.Fatal("expected empty session", err)
	}
	if stats := wb.MemoryStats(); stats.LoadedSessions != 11 || stats.ContentBytes != 10*responseSize {
		t.Fatal(stats)
	}
}
