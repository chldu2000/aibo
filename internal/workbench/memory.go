package workbench

import "github.com/chldu2000/aibo/internal/model"

// MemoryStats are counts of what the workbench holds in memory, for the
// memory profiler: aggregates only, never what was said.
type MemoryStats struct {
	// LoadedSessions are the sessions whose messages are in memory (read
	// from the database, or new this launch). Each session counts once.
	LoadedSessions int
	// Messages are the top-level messages of those sessions; a subagent's
	// messages are inside the tool call that ran it and do not count.
	Messages int
	// ContentBytes is the length in bytes of the messages' content: the
	// text, the thinking, the tool calls' input and output, and the same
	// of a subagent's messages. It is not the heap those messages take
	// (strings' headers, structs, maps, the raw events and the render's
	// copies are not in it). It is counted only when the workbench tracks
	// memory (Options.TrackMemory, ContentTracked); otherwise it is 0.
	ContentBytes   int64
	ContentTracked bool
	// ActiveAgents are the sessions with a native session running: an Agent
	// connected (a process, or a thread of a shared one). RunningTurns are
	// those replying now.
	ActiveAgents int
	RunningTurns int
}

// MemoryStats counts what the workbench holds. It reads the counts each
// session keeps as its messages change, so it holds the lock for one step
// per session, never per message, and reads nothing from the database.
func (w *Workbench) MemoryStats() MemoryStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	m := MemoryStats{ContentTracked: w.trackMemory}
	for _, s := range w.sessions {
		if s.native != nil {
			m.ActiveAgents++
		}
		if s.running {
			m.RunningTurns++
		}
		if !s.loaded {
			continue
		}
		m.LoadedSessions++
		m.Messages += len(s.msgs)
		m.ContentBytes += int64(s.content)
	}
	return m
}

// Showing says whether a window shows the session (Viewing) with its
// messages in memory: what the memory profiler's scenarios wait for after
// opening one.
func (w *Workbench) Showing(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok || !s.loaded {
		return false
	}
	for _, shown := range w.viewing {
		if shown == id {
			return true
		}
	}
	return false
}

// contentSize is a message's content in bytes, as MemoryStats counts it.
func contentSize(m *model.Message) int {
	n := len(m.Text) + len(m.Thinking)
	if m.Tool != nil {
		n += len(m.Tool.Input) + len(m.Tool.Output)
	}
	for i := range m.Children {
		n += contentSize(&m.Children[i])
	}
	return n
}

// measure counts message i's content again, after it changed or was added;
// it does nothing unless the workbench tracks memory (Options.TrackMemory).
// w.mu is held.
func (w *Workbench) measure(s *session, i int) {
	if !w.trackMemory {
		return
	}
	for len(s.sizes) < len(s.msgs) {
		s.sizes = append(s.sizes, 0)
	}
	n := contentSize(&s.msgs[i])
	s.content += n - s.sizes[i]
	s.sizes[i] = n
}

// measureAll counts every message, once they are loaded; nothing unless
// the workbench tracks memory. w.mu is held.
func (w *Workbench) measureAll(s *session) {
	if !w.trackMemory {
		return
	}
	s.sizes, s.content = make([]int, len(s.msgs)), 0
	for i := range s.msgs {
		w.measure(s, i)
	}
}
