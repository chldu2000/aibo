//go:build memprof

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Only accessed on the main thread. The first shell is the main window.
var retentionViews struct {
	mainCreated bool
	frames      [2]int
}

func retentionView(view func(*ui.Context)) func(*ui.Context) {
	index := 0
	if retentionViews.mainCreated {
		index = 1
	} else {
		retentionViews.mainCreated = true
	}
	return func(c *ui.Context) {
		view(c)
		retentionViews.frames[index]++
		if index == 0 {
			switch retentionViews.frames[0] {
			case 1:
				c.After(30 * time.Millisecond)
			case 2:
				close(probeReady)
			}
		}
	}
}

const longID = "retention_long"
const emptyID = "retention_empty"

func seedRetention(dir string) error {
	ws := filepath.Join(dir, "workspace")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("retention requires empty directory")
	}
	if err := os.Mkdir(ws, 0700); err != nil {
		return err
	}
	db, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.AddWorkspace(model.Workspace{ID: "ws", Path: ws, CreatedAt: at}); err != nil {
		return err
	}
	for _, id := range []string{longID, emptyID} {
		if err := db.CreateSession(model.Session{ID: id, WorkspaceID: "ws", Agent: agent.Kind(memprof.SeedAgent), Title: id, CreatedAt: at, ActiveAt: at}); err != nil {
			return err
		}
		at = at.Add(time.Hour)
	}
	_, err = db.AppendMessage(longID, model.Message{Kind: model.AgentReply, Text: strings.Repeat("x", responseSize), State: model.Done, CreatedAt: at, FinishedAt: at})
	return err
}

func runRetention(a *app, p *memprof.Session, info memprof.ProbeInfo) error {
	rounds, err := strconv.Atoi(os.Getenv("AIBO_MEMPROF_ROUNDS"))
	if err != nil || rounds < 1 || rounds > 100 {
		return fmt.Errorf("invalid rounds")
	}
	info.Bytes = responseSize
	info.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat("x", responseSize))))
	for i := 1; i <= rounds; i++ {
		for _, step := range []string{"open", "switch", "detached", "closed", "idle", "reopen"} {
			if err := retentionStep(a, step, info.SHA256); err != nil {
				return fmt.Errorf("%s: %w", step, err)
			}
			if _, err := memprof.TakeSnapshot(p.Sampler, fmt.Sprintf("r%d-%s", i, step), true, p.Build); err != nil {
				return err
			}
		}
	}
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.Sampler.Dir(), "probe.json"), b, 0600)
}

func retentionStep(a *app, step, digest string) error {
	if step == "idle" {
		time.Sleep(30 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mainLong := step == "open" || step == "reopen"
	switch step {
	case "open", "reopen", "switch":
		id := emptyID
		if mainLong {
			id = longID
		}
		if err := (shellDriver{a}).Open(ctx, id); err != nil {
			return err
		}
	case "detached":
		mygo.RunOnMain(func() { a.openWindow(longID) })
	case "closed":
		mygo.RunOnMain(func() {
			if w := a.own[longID]; w != nil {
				w.Close()
			}
		})
	}
	if err := waitUntil(ctx, step, func() (bool, error) {
		var attached bool
		mygo.RunOnMain(func() { attached = a.own[longID] != nil })
		return attached == (step == "detached") && a.wb.Showing(emptyID) == !mainLong && a.wb.Showing(longID) == (mainLong || attached), nil
	}); err != nil {
		return err
	}
	// Showing can precede layout. Wait for two subsequent completed frames.
	if step != "idle" {
		idx := 0
		if step == "detached" {
			idx = 1
		}
		for range 2 {
			var before int
			mygo.RunOnMain(func() {
				before = retentionViews.frames[idx]
				w := a.win.Load()
				if idx == 1 {
					w = a.own[longID]
				}
				if w != nil {
					w.Invalidate()
				}
			})
			if err := waitUntil(ctx, "layout", func() (bool, error) {
				var drawn bool
				mygo.RunOnMain(func() { drawn = retentionViews.frames[idx] > before })
				return drawn, nil
			}); err != nil {
				return err
			}
		}
	}
	if mainLong || step == "detached" {
		ms, err := a.wb.Messages(longID)
		if err != nil {
			return err
		}
		if len(ms) != 1 || ms[0].Kind != model.AgentReply || ms[0].State != model.Done || fmt.Sprintf("%x", sha256.Sum256([]byte(ms[0].Text))) != digest {
			return fmt.Errorf("message changed")
		}
	}
	return nil
}
