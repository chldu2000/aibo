package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
)

// Measure only the Workbench part of reopening a single 200 KiB reply.
// The SQLite page cache stays warm. UI rendering is outside this timing.
func BenchmarkHistoryMessages(b *testing.B) {
	w, err := Open(Options{DataDir: b.TempDir(), Agents: []agent.Agent{fake.New(fake.Demo)}})
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()
	ws, err := w.AddWorkspace(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	x, err := w.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		b.Fatal(err)
	}
	const size = 200 << 10
	_, err = w.st.AppendMessage(x.ID, model.Message{Kind: model.AgentReply, State: model.Done, Text: strings.Repeat("x", size)})
	if err != nil {
		b.Fatal(err)
	}
	w.mu.Lock()
	w.sessions[x.ID].loaded = false
	w.mu.Unlock()
	if _, err := w.Messages(x.ID); err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"reload", "cached"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if name == "reload" {
					w.mu.Lock()
					s := w.sessions[x.ID]
					s.loaded, s.msgs = false, nil
					w.mu.Unlock()
				}
				msgs, err := w.Messages(x.ID)
				if err != nil || len(msgs) != 1 || len(msgs[0].Text) != size {
					b.Fatal("wrong reply", err)
				}
			}
		})
	}
}

func TestHistoryGuards(t *testing.T) {
	native := &sampleTerminals{}
	for name, protected := range map[string]*session{
		"starting":      {starting: make(chan struct{})},
		"retry":         {retrying: &agent.Retrying{}},
		"approval":      {loose: []looseApproval{{a: &model.Approval{}}}},
		"read":          {native: native, background: &backgroundRead{native: native, pending: true}},
		"tool":          {native: native, backgroundCommands: map[int]bool{1: true}},
		"write failure": {unsaved: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := &Workbench{now: time.Now, sessions: map[string]*session{}}
			w.history.recent = []string{"a", "b", "c", "d", "guard", "e", "old"}
			for _, id := range w.history.recent {
				w.sessions[id] = &session{loaded: true}
			}
			protected.loaded = true
			w.sessions["guard"] = protected
			if got := w.trimHistories(); len(got) != 1 || got[0] != "old" || !protected.loaded {
				t.Fatalf("unexpected evictions %v", got)
			}
			w.history.recent = []string{"a", "b", "c", "d", "e", "guard"}
			if got := w.trimHistories(); len(got) != 0 {
				t.Fatalf("evicted protected session %v", got)
			}
		})
	}
}
