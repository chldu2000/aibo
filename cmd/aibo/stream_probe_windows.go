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
	"sync"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const responseSize = 200 << 10

var streamExperiment = streamProbe{laidOut: make(chan struct{})}

type streamProbe struct {
	mu                         sync.Mutex
	text                       strings.Builder
	done                       bool
	laidOut                    chan struct{}
	draw                       func(*ui.Context, model.Message)
	last, updates, finalFrames int
	font                       float32
}

func (s *streamProbe) view(c *ui.Context) {
	s.mu.Lock()
	text, done := s.text.String(), s.done
	s.mu.Unlock()
	if s.draw == nil {
		s.draw = shell.ProbeMessage()
	}
	s.font = c.Theme().FontSize
	m := model.Message{Kind: model.AgentReply, Text: text, State: model.Streaming}
	if done {
		m.State = model.Done
	}
	ui.Column(c).Width(720).Children(func() { s.draw(c, m) })
	s.recordUpdate(len(text))
	if done {
		s.finalFrames++
		if s.finalFrames == 1 {
			c.After(30 * time.Millisecond)
		}
		if s.finalFrames == 2 {
			close(s.laidOut)
		}
	}
}

// Coalesced invalidations expose only the last prefix to the renderer.
func (s *streamProbe) recordUpdate(length int) {
	if length != s.last {
		s.last = length
		s.updates++
	}
}

func (s *streamProbe) waitLayout(timeout time.Duration) error {
	select {
	case <-s.laidOut:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("layout timeout")
	}
}

func checkStream(text string, count, want int, done bool) error {
	if !done || count != want || len(text) != responseSize || strings.Trim(text, "x") != "" {
		return fmt.Errorf("invalid reply: %d chunks %d bytes", count, len(text))
	}
	return nil
}
func (s *streamProbe) run(p *memprof.Session, info memprof.ProbeInfo, w *mygo.Window) error {
	n, err := strconv.Atoi(os.Getenv("AIBO_MEMPROF_BYTES"))
	if err != nil || !(n == 1 || n == 20 || n == 100 || n == 400 || n == 1600) {
		return fmt.Errorf("invalid chunk count")
	}
	ctx := context.Background()
	session, err := fake.New(func(ctx context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
		chunk := strings.Repeat("x", responseSize/n)
		start := time.Now()
		for i := 1; i <= n; i++ {
			if n > 1 {
				time.Sleep(time.Until(start.Add(4 * time.Second * time.Duration(i) / time.Duration(n))))
			}
			if ctx.Err() != nil {
				return
			}
			emit(agent.ReplyDelta{ReplyID: "probe", Text: chunk})
		}
		emit(agent.ReplyDone{ReplyID: "probe"})
	}).Start(ctx, agent.StartOptions{})
	if err != nil {
		return err
	}
	defer session.Close()
	snap := func(name string) error { _, err := memprof.TakeSnapshot(p.Sampler, name, true, p.Build); return err }
	if err := snap("start"); err != nil {
		return err
	}
	start := time.Now()
	if err := session.Send(ctx, agent.Turn{Text: "probe"}); err != nil {
		return err
	}
	count := 0
	done := false
events:
	for e := range session.Events() {
		switch v := e.(type) {
		case agent.ReplyDelta:
			s.mu.Lock()
			s.text.WriteString(v.Text)
			s.mu.Unlock()
			count++
			if n > 1 {
				w.Invalidate()
			}
		case agent.ReplyDone:
			done = true
		case agent.TurnEnded:
			break events
		}
	}
	elapsed := time.Since(start).Milliseconds()
	text := s.text.String()
	if err := checkStream(text, count, n, done); err != nil {
		return err
	}
	s.mu.Lock()
	s.done = true
	s.mu.Unlock()
	w.Invalidate()
	if err := s.waitLayout(15 * time.Second); err != nil {
		return err
	}
	var updates int
	mygo.RunOnMain(func() { updates = s.updates; info.FontSize = s.font })
	layout := time.Since(start).Milliseconds()
	if err := snap("final"); err != nil {
		return err
	}
	time.Sleep(30 * time.Second)
	if err := snap("idle"); err != nil {
		return err
	}
	info.Bytes = len(text)
	info.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	b, err := json.Marshal(struct {
		memprof.ProbeInfo
		Chunks, Updates  int
		EmitMS, LayoutMS int64
	}{info, count, updates, elapsed, layout})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.Sampler.Dir(), "probe.json"), b, 0600)
}
