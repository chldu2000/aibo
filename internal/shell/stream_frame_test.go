package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/egoist/mygo/ui"
)

func TestStreamingFrame(t *testing.T) {
	var v sessionView
	now := time.Unix(100, 0)
	m := model.Message{Seq: 1, Kind: model.AgentReply, State: model.Streaming, Text: "你好"}
	check := func(ms int, want string, wait time.Duration) {
		t.Helper()
		text, d := v.streamFrame(m, now.Add(time.Duration(ms)*time.Millisecond))
		if text != want || d != wait {
			t.Fatalf("at %dms: got %d bytes, delay %s, want %d bytes, %s", ms, len(text), d, len(want), wait)
		}
	}
	check(0, m.Text, 0)
	m.Text += "世界"
	check(1, m.Text, 0)
	first := strings.Repeat("a", 32<<10)
	m.Text = first
	check(2, first, 0)
	if v.frame.batched {
		t.Fatal("first update should keep normal pacing")
	}
	m.Text += "你好"
	check(12, first, 110*time.Millisecond)
	m.Text += "世界"
	check(112, first, 10*time.Millisecond)
	check(122, m.Text, 0)
	if !v.frame.batched {
		t.Fatal("batch lost when deadline elapsed")
	}
	m.Text = "b" + m.Text
	check(123, m.Text, 0)
	if v.frame.batched {
		t.Fatal("replacement inherited pacing")
	}
	m.Seq++
	m.Text += "!"
	check(124, m.Text, 0)
	m.Text += "end"
	m.State = model.Done
	check(125, m.Text, 0)
	if v.frame.text != "" {
		t.Fatal("retained completed text")
	}
}

func TestLongReplyRendersFinalText(t *testing.T) {
	for _, state := range []model.MessageState{model.Done, model.Interrupted} {
		var s Shell
		var v sessionView
		m := model.Message{Kind: model.AgentReply, Seq: 1, State: model.Streaming, Text: strings.Repeat("x", longReplyBytes)}
		tt := ui.NewTester(func(c *ui.Context) { s.reply(c, &v, m) }, 800, 600)
		tt.Frame()
		m.Text += " tail"
		tt.Frame()
		m.Text += " 最终内容"
		m.State = state
		tt.Frame()
		if !tt.HasText("最终内容") {
			t.Fatalf("missing final text for %v", state)
		}
	}
}

func TestOffscreenStreamFinish(t *testing.T) {
	var v sessionView
	m := model.Message{Seq: 3, Kind: model.AgentReply, State: model.Streaming, Text: strings.Repeat("x", 10000)}
	v.streamFrame(m, time.Now())
	m.State = model.Interrupted
	v.upsert(m)
	if v.frame.text != "" || v.msgs[0].Text != m.Text {
		t.Fatal("stale frame or lost message")
	}
}

func TestStreamFramePacing(t *testing.T) {
	for _, tc := range []struct{ size, interval int }{
		{longReplyBytes - 1000, 0}, {longReplyBytes, 60}, {32 << 10, 120},
	} {
		var v sessionView
		start := time.Unix(100, 0)
		m := model.Message{Seq: 1, State: model.Streaming, Text: strings.Repeat("x", tc.size)}
		changes := 0
		last := ""
		for ms := 0; ms < 600; ms++ {
			m.Text += "x"
			text, _ := v.streamFrame(m, start.Add(time.Duration(ms)*time.Millisecond))
			if text != last {
				changes++
				last = text
			}
		}
		want := 600
		if tc.interval > 0 {
			want /= tc.interval
		}
		if changes != want {
			t.Errorf("%d bytes: got %d updates, want %d", tc.size, changes, want)
		}
		text, wait := v.streamFrame(m, start.Add(600*time.Millisecond))
		if text != m.Text || wait != 0 {
			t.Fatal("paused stream left pending text")
		}
	}
}

func TestSparseLongRepliesKeepNormalReveal(t *testing.T) {
	var v sessionView
	m := model.Message{Seq: 1, Kind: model.AgentReply, State: model.Streaming}
	now := time.Unix(100, 0)
	for range 20 {
		m.Text += strings.Repeat("x", 10<<10)
		text, wait := v.streamFrame(m, now)
		if text != m.Text || wait != 0 || v.frame.batched {
			t.Fatal("sparse updates were batched")
		}
		now = now.Add(200 * time.Millisecond)
	}
}
