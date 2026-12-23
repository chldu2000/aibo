package shell

import (
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/model"
)

// Keep one displayed prefix per view. The workbench and the view's message
// list always have the full text, including while the next frame is pending.
type replyFrame struct {
	seq     int
	text    string
	due     time.Time
	batched bool
}

const longReplyBytes = 8 << 10

// Only batch appends. A correction, another reply or the end of a turn
// must be visible immediately. Repaints never push the deadline back.
func (v *sessionView) streamFrame(m model.Message, now time.Time) (string, time.Duration) {
	f := &v.frame
	if m.State != model.Streaming || len(m.Text) < longReplyBytes {
		if f.seq == m.Seq {
			*f = replyFrame{}
		}
		return m.Text, 0
	}
	continuing := f.seq == m.Seq && strings.HasPrefix(m.Text, f.text)
	if continuing {
		if len(m.Text) == len(f.text) {
			return f.text, 0
		}
		if now.Before(f.due) {
			f.batched = true
			return f.text, f.due.Sub(now)
		}
	}
	interval := 60 * time.Millisecond
	if len(m.Text) >= 32<<10 {
		interval = 120 * time.Millisecond
	}
	*f = replyFrame{seq: m.Seq, text: m.Text, due: now.Add(interval), batched: continuing && f.batched}
	return m.Text, 0
}
