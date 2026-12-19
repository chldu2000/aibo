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
