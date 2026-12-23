//go:build memprof

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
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

func retentionCount() (int, error) {
	raw := os.Getenv("AIBO_MEMPROF_SESSIONS")
	if raw == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 100 {
		return 0, fmt.Errorf("invalid retention session count")
	}
	return n, nil
}

func retentionReply(i int) (string, string) {
	if i == 1 {
		return longID, strings.Repeat("x", responseSize)
	}
	key := fmt.Sprintf("%03d", i)
	return longID + key, strings.Repeat(key+"x", responseSize/4)
}

func seedRetention(dir string) error {
	count, err := retentionCount()
	if err != nil {
		return err
	}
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
	for i := 1; i <= count+1; i++ {
		id, body := emptyID, ""
		if i <= count {
			id, body = retentionReply(i)
		}
		if err := db.CreateSession(model.Session{ID: id, WorkspaceID: "ws", Agent: agent.Kind(memprof.SeedAgent), Title: id, CreatedAt: at, ActiveAt: at}); err != nil {
			return err
		}
		if body != "" {
			if _, err := db.AppendMessage(id, model.Message{Kind: model.AgentReply, Text: body, State: model.Done, CreatedAt: at, FinishedAt: at}); err != nil {
				return err
			}
		}
		at = at.Add(time.Hour)
	}
	return nil
}

type retentionTarget struct{ id, digest string }

func runRetention(a *app, p *memprof.Session, info memprof.ProbeInfo) error {
	rounds, err := strconv.Atoi(os.Getenv("AIBO_MEMPROF_ROUNDS"))
	if err != nil || rounds < 1 || rounds > 100 {
		return fmt.Errorf("invalid rounds")
	}
	count, err := retentionCount()
	if err != nil {
		return err
	}
	info.Bytes = count * responseSize
	h := sha256.New()
	targets := make([]retentionTarget, count)
	for j := range targets {
		id, body := retentionReply(j + 1)
		h.Write([]byte(body))
		targets[j] = retentionTarget{id, fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
	}
	info.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
	if policy := os.Getenv("AIBO_MEMPROF_RELEASE"); policy != "" {
		err = measureRelease(a, p, targets, rounds, policy)
	} else {
		err = measureRetention(a, p, targets, rounds)
	}
	if err != nil {
		return err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.Sampler.Dir(), "probe.json"), b, 0600)
}

func measureRetention(a *app, p *memprof.Session, targets []retentionTarget, rounds int) error {
	count := len(targets)
	for i := 1; i <= rounds; i++ {
		steps := []string{"open", "switch", "detached", "closed", "idle", "reopen"}
		if count > 1 {
			steps = []string{"switch", "idle"}
			for j, t := range targets {
				if err := retentionStep(a, "open", t.id, t.digest); err != nil {
					return fmt.Errorf("open %s: %w", t.id, err)
				}
				if _, err := memprof.TakeSnapshot(p.Sampler, fmt.Sprintf("r%d-open%d", i, j+1), true, p.Build); err != nil {
					return err
				}
			}
		}
		last := targets[count-1]
		for _, step := range steps {
			if err := retentionStep(a, step, last.id, last.digest); err != nil {
				return fmt.Errorf("%s: %w", step, err)
			}
			if _, err := memprof.TakeSnapshot(p.Sampler, fmt.Sprintf("r%d-%s", i, step), true, p.Build); err != nil {
				return err
			}
		}
	}
	return nil
}

// Use marks rather than heap profiles: a forced GC at each switch would
// change the scavenger's workload before the policy under test runs.
func measureRelease(a *app, p *memprof.Session, targets []retentionTarget, rounds int, policy string) error {
	mark := func(name string, elapsed time.Duration) error {
		_, err := p.Sampler.Mark(memprof.PhaseMark, name, strconv.FormatInt(elapsed.Microseconds(), 10))
		return err
	}
	open := func(name string, t retentionTarget) error {
		start := time.Now()
		if err := retentionStep(a, "open", t.id, t.digest); err != nil {
			return err
		}
		return mark(name, time.Since(start))
	}
	if err := mark("start", 0); err != nil {
		return err
	}
	for i := 1; i <= rounds; i++ {
		for j, t := range targets {
			if err := open(fmt.Sprintf("r%d-open%d", i, j+1), t); err != nil {
				return err
			}
		}
	}
	if err := retentionStep(a, "switch", targets[len(targets)-1].id, ""); err != nil {
		return err
	}
	idle := time.Now()
	for _, seconds := range []int{0, 30, 60, 120} {
		time.Sleep(time.Until(idle.Add(time.Duration(seconds) * time.Second)))
		if err := mark(fmt.Sprintf("idle%d", seconds), 0); err != nil {
			return err
		}
		if seconds == 30 {
			start := time.Now()
			switch policy {
			case "default":
			case "gc":
				runtime.GC()
			case "free":
				debug.FreeOSMemory()
			default:
				return fmt.Errorf("invalid release policy %q", policy)
			}
			if err := mark("after", time.Since(start)); err != nil {
				return err
			}
		}
	}
	return open("resume", targets[0])
}

var retentionOffset atomic.Int64

func retentionNow() time.Time {
	return time.Now().Add(time.Duration(retentionOffset.Load()))
}

func retentionStep(a *app, step, replyID, digest string) error {
	if step == "idle" {
		time.Sleep(30 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mainLong := step == "open" || step == "reopen"
	switch step {
	case "open", "reopen", "switch":
		if probeNow != nil {
			retentionOffset.Add(int64(61 * time.Second))
		}
		id := emptyID
		if mainLong {
			id = replyID
		}
		if err := (shellDriver{a}).Open(ctx, id); err != nil {
			return err
		}
	case "detached":
		mygo.RunOnMain(func() { a.openWindow(replyID) })
	case "closed":
		mygo.RunOnMain(func() {
			if w := a.own[replyID]; w != nil {
				w.Close()
			}
		})
	}
	if err := waitUntil(ctx, step, func() (bool, error) {
		var attached bool
		mygo.RunOnMain(func() { attached = a.own[replyID] != nil })
		return attached == (step == "detached") && a.wb.Showing(emptyID) == !mainLong && a.wb.Showing(replyID) == (mainLong || attached), nil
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
					w = a.own[replyID]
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
		ms, err := a.wb.Messages(replyID)
		if err != nil {
			return err
		}
		if len(ms) != 1 || ms[0].Kind != model.AgentReply || ms[0].State != model.Done || fmt.Sprintf("%x", sha256.Sum256([]byte(ms[0].Text))) != digest {
			return fmt.Errorf("message changed")
		}
	}
	return nil
}
