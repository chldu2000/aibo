package workbench_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// Prebuild equal-size chunks so the fixture costs nothing inside the timer.
// A block is 128 bytes and no event splits a UTF-8 character.
func streamEvents(kind string, chunks int) ([]agent.Event, string) {
	block := "## 内存测试\n\n| 项目 | 值 |\n|---|---|\n| heap | 42 |\n\n```go\nfmt.Println(42)\n```\n"
	body := strings.Repeat(block+strings.Repeat(" ", 127-len(block))+"\n", 1600)
	var events []agent.Event
	if kind == "tool" {
		events = append(events, agent.ToolStarted{ToolID: "t", Name: "shell"})
	}
	for i := range chunks {
		text := body[i*len(body)/chunks : (i+1)*len(body)/chunks]
		switch kind {
		case "reply":
			events = append(events, agent.ReplyDelta{ReplyID: "r", Text: text})
		case "thinking":
			events = append(events, agent.ThinkingDelta{ReplyID: "r", Text: text})
		case "tool":
			events = append(events, agent.ToolOutputDelta{ToolID: "t", Text: text})
		}
	}
	if kind == "tool" {
		events = append(events, agent.ToolFinished{ToolID: "t", KeepStreamedOutput: true})
	} else {
		events = append(events, agent.ReplyDone{ReplyID: "r"})
	}
	return events, body
}

// BenchmarkWorkbenchStream measures a burst from Send through TurnEnded,
// including the real store and change delivery, without rendering or sleeps.
func BenchmarkWorkbenchStream(b *testing.B) {
	for _, kind := range []string{"reply", "thinking", "tool"} {
		for _, chunks := range []int{20, 400, 1600} {
			b.Run(fmt.Sprintf("%s/%d", kind, chunks), func(b *testing.B) {
				events, body := streamEvents(kind, chunks)
				f := fake.New(func(_ context.Context, _ agent.StartOptions, _ agent.Turn, emit func(agent.Event)) {
					for _, e := range events {
						emit(e)
					}
				})
				w, err := workbench.Open(workbench.Options{DataDir: b.TempDir(), Agents: []agent.Agent{f}})
				if err != nil {
					b.Fatal(err)
				}
				defer w.Close()
				ws, err := w.AddWorkspace(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				s, err := w.NewSession(ws.ID, fake.Kind, "fake-model")
				if err != nil {
					b.Fatal(err)
				}
				done := make(chan *model.Message, 1)
				ended := make(chan struct{}, 1)
				w.Subscribe(func(c workbench.Change) {
					if c.SessionID == s.ID && c.Message == nil && !w.Status(s.ID).Running {
						select {
						case ended <- struct{}{}:
						default:
						}
					}
					if m := c.Message; m != nil && m.Kind != model.UserMessage && m.State == model.Done {
						done <- m
					}
				})
				guard := time.After(5 * time.Minute)
				b.ReportAllocs()
				b.SetBytes(int64(len(body)))
				for b.Loop() {
					if err := w.Send(s.ID, "go"); err != nil {
						b.Fatal(err)
					}
					select {
					case m := <-done:
						got := m.Text
						if kind == "thinking" {
							got = m.Thinking
						} else if kind == "tool" {
							got = m.Tool.Output
						}
						if got != body {
							b.Fatal("incomplete stream")
						}
					case <-guard:
						b.Fatal("stream timed out")
					}
					for w.Status(s.ID).Running {
						select {
						case <-guard:
							b.Fatal("turn timed out")
						case <-ended:
						}
					}
				}
			})
		}
	}
}
