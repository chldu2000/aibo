package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestPendingReplyBoundaries(t *testing.T) {
	wakes := 0
	s := Shell{opts: Options{Wake: func() { wakes++ }}}
	first := workbench.Change{SessionID: "a", Message: &model.Message{Kind: model.AgentReply, Seq: 1, State: model.Streaming, Text: "a"}}
	latest := workbench.Change{SessionID: "a", Message: &model.Message{Kind: model.AgentReply, Seq: 1, State: model.Streaming, Text: "ab"}}
	for _, barrier := range []workbench.Change{
		{SessionID: "a"},
		{SessionID: "b", Message: first.Message},
		{SessionID: "a", Message: &model.Message{Kind: model.AgentReply, Seq: 2, State: model.Streaming}},
		{SessionID: "a", Message: &model.Message{Kind: model.ToolCall, Seq: 1, State: model.Streaming}},
		{SessionID: "a", Message: &model.Message{Kind: model.AgentReply, Seq: 1, State: model.Done}},
		{SessionID: "a", Message: &model.Message{Kind: model.AgentReply, Seq: 1, State: model.Interrupted}},
	} {
		s.pending, wakes = nil, 0
		for _, c := range []workbench.Change{first, latest, barrier, first, latest} {
			s.enqueueChange(c)
		}
		if !slices.Equal(s.pending, []workbench.Change{latest, barrier, latest}) || wakes != 3 {
			t.Fatalf("barrier %+v: queue %v, wakes %d", barrier, s.pending, wakes)
		}
	}
}

func BenchmarkPendingReplies(b *testing.B) {
	text := strings.Repeat("中文 **reply**\n", 16)
	var burst [16]workbench.Change
	for i := range burst {
		burst[i] = workbench.Change{SessionID: "a", Message: &model.Message{
			Kind: model.AgentReply, Seq: 1, State: model.Streaming, Text: text[:(i+1)*len("中文 **reply**\n")],
		}}
	}
	wakes := 0
	s := Shell{opts: Options{Wake: func() { wakes++ }}}
	b.ReportAllocs()
	for b.Loop() {
		for _, c := range burst {
			s.enqueueChange(c)
		}
		s.pending = nil
	}
	b.ReportMetric(float64(wakes)/float64(b.N), "wakes/burst")
}
