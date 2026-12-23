package workbench

import (
	"strings"

	"github.com/chldu2000/aibo/internal/model"
)

// A message is either a reply (text and thinking) or a tool (output).
// Keep builders out of model.Message: messages are copied for subscribers,
// and both the message and child slices can move as the turn grows.
type messageStream struct {
	body     strings.Builder
	thinking strings.Builder
	children map[string]*messageStream
}

func (s *session) stream(seq int) *messageStream {
	if s.streams == nil {
		s.streams = make(map[int]*messageStream)
	}
	if s.streams[seq] == nil {
		s.streams[seq] = &messageStream{}
	}
	return s.streams[seq]
}

func (m *messageStream) child(id string) *messageStream {
	if m.children == nil {
		m.children = make(map[string]*messageStream)
	}
	if m.children[id] == nil {
		m.children[id] = &messageStream{}
	}
	return m.children[id]
}

// The first delta or a replacement may already be in dst. Builder only
// appends beyond the published prefix, so previous snapshots stay immutable.
func appendDelta(b *strings.Builder, dst *string, delta string) {
	if delta == "" {
		return
	}
	if b.Len() == 0 {
		if *dst == "" {
			*dst = delta
			return
		}
		b.Grow(len(*dst) + len(delta))
		b.WriteString(*dst)
	}
	b.WriteString(delta)
	*dst = b.String()
}

// Completed messages can live for the rest of the session. Give back large
// unused tails once, before publishing the final snapshot.
func (m *messageStream) finish(msg *model.Message) {
	if m == nil {
		return
	}
	trim := func(b *strings.Builder, dst *string) {
		if b.Cap()-b.Len() >= 8<<10 && len(*dst) == b.Len() {
			*dst = strings.Clone(*dst)
		}
	}
	if msg.Tool != nil {
		trim(&m.body, &msg.Tool.Output)
	} else {
		trim(&m.body, &msg.Text)
		trim(&m.thinking, &msg.Thinking)
	}
	for i := range msg.Children {
		c := &msg.Children[i]
		m.children[c.AgentID].finish(c)
	}
}
