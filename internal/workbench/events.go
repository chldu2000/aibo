package workbench

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// itemKey keys a turn's item: a reply ("r"), tool call ("t") or plan ("p")
// by its Agent ID.
func itemKey(kind, id string) string { return kind + ":" + id }

// handle records one event of a session's native session from.
func (w *Workbench) handle(id string, from agent.Session, ev agent.Event) {
	now := w.now()
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil || s.native != from {
		// Deleted, or a native session let go (detach) still talking.
		w.mu.Unlock()
		return
	}
	// A connected Agent can still send events after history eviction.
	if !s.loaded {
		switch ev.(type) {
		case agent.ReplyDelta, agent.ThinkingDelta, agent.ReplyDone, agent.ToolStarted,
			agent.ToolUpdated, agent.ToolOutputDelta, agent.ToolFinished, agent.PlanUpdated,
			agent.ApprovalRequested, agent.Compacted, agent.ContextReset:
			if err := w.load(id, s); err != nil {
				s.err = &Failure{StepSave, err}
				w.mu.Unlock()
				w.notify(Change{SessionID: id})
				return
			}
		}
	}
	if s.items == nil {
		s.items = map[string]int{}
	}
	var changed []model.Message
	lateTool := -1
	// touched marks message i as changed; flush writes it now rather than
	// at the next flush.
	touched := map[int]bool{}
	touch := func(i int, flush bool) {
		touched[i] = touched[i] || flush
	}
	// Anything but another retry, or what it uses: the Agent got on.
	switch ev.(type) {
	case agent.Retrying, agent.Delivered, agent.SteerFailed, agent.SettingsReported, agent.ModeReported, agent.CollaborationModeReported, agent.CommandsChanged, agent.ContextUsage, agent.GoalChanged:
	default:
		s.retrying = nil
	}
	switch e := ev.(type) {
	case agent.Retrying:
		w.log.Warn("agent retrying", "session", id, "message", e.Message)
		if s.running {
			s.retrying = &e
		}
	case agent.Delivered:
		var m *model.Message
		if q := s.steered(e.TurnID); q != nil {
			m = w.joined(id, s, q, e.By)
		} else {
			m = w.confirmed(id, s, e)
		}
		if m != nil {
			changed = append(changed, *m)
		}
	case agent.TurnStarted:
		q := s.steered(e.InputID)
		if q == nil {
			w.log.Warn("turn begun with a message not known", "session", id)
			break
		}
		record := w.begun
		if s.running {
			record = w.joined
		}
		began := !s.running
		if m := record(id, s, q, e.By); m != nil {
			changed = append(changed, *m)
			if began {
				w.checkpointed(id, s, e.Checkpoint)
			}
		}
	case agent.SteerFailed:
		w.steerFailed(id, s, e.InputID, e.Err)
	case agent.GoalChanged:
		w.goalChanged(id, s, e.Goal)
	case agent.GoalTurnStarted:
		w.goalTurn(id, s, from, e)
	case agent.SettingsReported:
		s.reported = e
	case agent.CollaborationModeReported:
		w.collaborationModeReported(id, s, e)
	case agent.CommandsChanged:
		if s.info.ReadOnly {
			break // it runs without them, which says nothing of the others
		}
		w.log.Info("agent commands told", "session", id, "commands", len(e.Commands))
		w.commandsTold(s, e.Commands)
		defer w.notify(Change{})
	case agent.ModeReported:
		if s.info.ReadOnly {
			break // how the adapter holds it to reading, no mode of its own
		}
		s.reportedMode = e.ID
		// The Agent changed its mode itself, as Claude Code leaving plan
		// mode: the session follows, and starts again in it.
		if e.ID != "" && s.info.Mode != "" && e.ID != s.info.Mode {
			w.log.Info("agent changed its mode", "session", id, "from", s.info.Mode, "to", e.ID)
			if err := w.st.SetApproval(id, e.ID, s.info.Rules); err == nil {
				s.info.Mode = e.ID
			}
		}
	case agent.NativeSessionStarted:
		if e.ID != "" && e.ID != s.info.NativeID() {
			err := w.st.AddNativeSession(id, e.ID, now)
			var managed *store.ManagedError
			if errors.As(err, &managed) {
				changed, native := w.refuseNative(id, s, managed)
				w.mu.Unlock()
				// Not waited for: closing may wait for this pump to take what
				// the Agent still tells.
				go native.Close()
				for _, m := range changed {
					w.notify(Change{SessionID: id, Message: &m})
				}
				w.notify(Change{SessionID: id})
				return
			}
			if err != nil {
				w.log.Warn("saving the native session", "session", id, "error", err.Error())
				break
			}
			if s.info.NativeID() != "" {
				s.pause(PausedReset)
				s.info.ContextUsed, s.info.ContextSize = 0, 0
			}
			s.info.NativeIDs, s.info.NextFork = append(s.info.NativeIDs, e.ID), nil
		}
	case agent.ContextUsage:
		used, size := s.info.ContextUsed, s.info.ContextSize
		if e.Used > 0 {
			used = e.Used
		}
		if e.Size > 0 {
			size = e.Size
		}
		w.setContextUsage(s, used, size)
	case agent.ReplyDelta:
		if e.Parent != "" {
			w.child(s, e.Parent, now, touch, func(p *model.Message) {
				c := childItem(p, "r:"+e.ReplyID, model.AgentReply, now)
				appendDelta(&s.stream(p.Seq).child(c.AgentID).body, &c.Text, e.Text)
			})
			break
		}
		if i, created, ok := w.item(id, s, itemKey("r", e.ReplyID), model.Message{Kind: model.AgentReply, Text: e.Text, Raw: e.Raw, CommandOutput: e.CommandOutput, CreatedAt: now}); ok {
			if !created {
				m := &s.msgs[i]
				if e.Replace {
					s.stream(m.Seq).body.Reset()
					m.Text = ""
				}
				appendDelta(&s.stream(m.Seq).body, &m.Text, e.Text)
				if len(e.Raw) > 0 {
					s.msgs[i].Raw = e.Raw
				}
			}
			touch(i, false)
		}
	case agent.ThinkingDelta:
		if e.Parent != "" {
			w.child(s, e.Parent, now, touch, func(p *model.Message) {
				c := childItem(p, "r:"+e.ReplyID, model.AgentReply, now)
				appendDelta(&s.stream(p.Seq).child(c.AgentID).thinking, &c.Thinking, e.Text)
			})
			break
		}
		if i, _, ok := w.item(id, s, itemKey("r", e.ReplyID), model.Message{Kind: model.AgentReply, CreatedAt: now}); ok {
			m := &s.msgs[i]
			if e.Replace {
				s.stream(m.Seq).thinking.Reset()
				m.Thinking = ""
			}
			appendDelta(&s.stream(m.Seq).thinking, &m.Thinking, e.Text)
			touch(i, false)
		}
	case agent.ReplyDone:
		if e.Parent != "" {
			w.child(s, e.Parent, now, touch, func(p *model.Message) {
				c := childItem(p, "r:"+e.ReplyID, model.AgentReply, now)
				if e.Text != "" {
					c.Text = e.Text
				}
				c.State, c.FinishedAt = model.Done, now
				if stream := s.streams[p.Seq]; stream != nil {
					stream.children[c.AgentID].finish(c)
					delete(stream.children, c.AgentID)
				}
			})
			break
		}
		i, ok := s.items[itemKey("r", e.ReplyID)]
		if !ok && e.Text != "" {
			// A reply that came whole, without deltas.
			i, _, ok = w.item(id, s, itemKey("r", e.ReplyID), model.Message{Kind: model.AgentReply, CreatedAt: now})
		}
		if !ok || s.msgs[i].State.Ended() {
			break
		}
		m := &s.msgs[i]
		if e.Text != "" {
			m.Text = e.Text
		}
		if len(e.Raw) > 0 {
			m.Raw = e.Raw
		}
		m.CommandOutput = m.CommandOutput || e.CommandOutput
		m.State, m.FinishedAt = model.Done, now
		touch(i, true)
	case agent.ToolStarted:
		tool := &model.Tool{Name: e.Name, Input: e.Input, ChildThread: e.ChildThread, Changes: e.Changes}
		if e.NativeThread != "" {
			tool.NativeThread, tool.NativeItem = e.NativeThread, e.ToolID
		}
		if e.Parent != "" {
			w.child(s, e.Parent, now, touch, func(p *model.Message) {
				c := childItem(p, "t:"+e.ToolID, model.ToolCall, now)
				c.Tool = tool
			})
			break
		}
		if i, _, ok := w.item(id, s, itemKey("t", e.ToolID), model.Message{Kind: model.ToolCall, Tool: tool, Raw: e.Raw, CreatedAt: now}); ok {
			// An approval request that came first goes on its call.
			for k, l := range s.loose {
				if l.toolID == e.ToolID {
					s.msgs[i].Tool.Approval = l.a
					s.loose = append(s.loose[:k:k], s.loose[k+1:]...)
					break
				}
			}
			touch(i, true)
		}
	case agent.ToolUpdated:
		i, ok := s.items[itemKey("t", e.ToolID)]
		if ok && !s.msgs[i].State.Ended() && s.msgs[i].Tool != nil {
			t := s.msgs[i].Tool
			if e.Name != "" {
				t.Name = e.Name
			}
			if len(e.Input) != 0 {
				t.Input = e.Input
			}
			if e.Output != nil {
				if stream := s.streams[s.msgs[i].Seq]; stream != nil {
					stream.body.Reset()
				}
				t.Output = *e.Output
				t.Truncated = len(t.Output) > model.MaxToolOutput
				if t.Truncated {
					t.Output = strings.ToValidUTF8(t.Output[:model.MaxToolOutput], "")
				}
			}
			touch(i, false)
		}
	case agent.ToolOutputDelta:
		i, ok := s.items[itemKey("t", e.ToolID)]
		if !ok || s.msgs[i].State.Ended() {
			break
		}
		t := s.msgs[i].Tool
		if t == nil || t.Truncated || e.Text == "" {
			break
		}
		room := model.MaxToolOutput - len(t.Output)
		chunk := e.Text
		if len(chunk) > room {
			chunk = strings.ToValidUTF8(chunk[:room], "")
			t.Truncated = true
		}
		appendDelta(&s.stream(s.msgs[i].Seq).body, &t.Output, chunk)
		touch(i, false)
	case agent.ToolFinished:
		finish := func(m *model.Message) {
			if m.Tool == nil {
				m.Tool = &model.Tool{}
			}
			out := e.Output
			if e.KeepStreamedOutput {
				out = m.Tool.Output
			} else {
				m.Tool.Truncated = false
			}
			if len(out) > model.MaxToolOutput {
				out = strings.ToValidUTF8(out[:model.MaxToolOutput], "")
				m.Tool.Truncated = true
			}
			m.Tool.Output, m.Tool.IsError, m.Tool.Done = out, e.IsError, true
			// A cancellation can finish the call before TurnEnded.
			if m.Tool.Approval.Pending() {
				m.Tool.Approval.Expired = true
			}
			m.Tool.Declined, m.Tool.ExitCode = e.Declined, e.ExitCode
			if e.Changes != nil {
				m.Tool.Changes = e.Changes
			}
			m.State, m.FinishedAt = model.Done, now
		}
		if e.Parent != "" {
			w.child(s, e.Parent, now, touch, func(p *model.Message) {
				finish(childItem(p, "t:"+e.ToolID, model.ToolCall, now))
			})
			break
		}
		i, ok := s.items[itemKey("t", e.ToolID)]
		if ok && e.NativeThread != "" {
			t := s.msgs[i].Tool
			ok = t != nil && t.NativeThread == e.NativeThread && t.NativeItem == e.ToolID
		}
		if !ok && e.NativeThread != "" && e.ToolID != "" {
			// Background commands can complete after turn/completed.
			for j := len(s.msgs) - 1; j >= 0; j-- {
				t := s.msgs[j].Tool
				if t != nil && t.NativeThread == e.NativeThread && t.NativeItem == e.ToolID && !t.Done {
					i, ok = j, true
					break
				}
			}
		}
		if !ok {
			break
		}
		if m := &s.msgs[i]; m.State.Ended() {
			if m.State != model.Interrupted || e.NativeThread == "" || e.ToolID == "" || m.Tool.Done {
				break
			}
			lateTool = i
		}
		finish(&s.msgs[i])
		if s.backgroundCommands[i] {
			delete(s.backgroundCommands, i)
			w.history.check = true
		}
		if len(e.Raw) > 0 {
			s.msgs[i].Raw = e.Raw
		}
		// The subagent's messages ended with it.
		for c := range s.msgs[i].Children {
			if ch := &s.msgs[i].Children[c]; !ch.State.Ended() {
				ch.State, ch.FinishedAt = model.Done, now
			}
		}
		touch(i, true)
	case agent.PlanUpdated:
		key := itemKey("p", e.PlanID)
		if i, ok := s.items[key]; ok && !s.msgs[i].State.Ended() {
			s.msgs[i].Plan, s.msgs[i].Text = e.Items, planText(e.Items)
			touch(i, true)
			break
		}
		if i, _, ok := w.item(id, s, key, model.Message{Kind: model.Plan, Plan: e.Items, Text: planText(e.Items), Raw: e.Raw, CreatedAt: now}); ok {
			touch(i, true)
		}
	case agent.ApprovalRequested:
		if s.info.ReadOnly {
			go w.refuseRequest(id, from, e)
			break
		}
		w.attention(id, s)
		a := &model.Approval{ID: e.ID, Action: e.Action, Tool: e.Tool, WriteRoot: e.WriteRoot, Command: e.Command, Cwd: e.Cwd, Reason: e.Reason, Diff: e.Diff, Plan: e.Plan,
			Paths: e.Paths, Input: e.Input, Options: e.Options, Questions: e.Questions, Outside: w.outside(s, e.Paths)}
		if i, ok := s.items[itemKey("t", e.ToolID)]; ok && !s.msgs[i].State.Ended() && s.msgs[i].Tool != nil {
			s.msgs[i].Tool.Approval = a
			touch(i, true)
			break
		}
		s.loose = append(s.loose, looseApproval{toolID: e.ToolID, a: a})
	case agent.ApprovalExpired:
		if _, a, err := w.pendingApproval(id, e.ID); err == nil {
			a.Expired = true
			if m := w.recordApproval(id, s, a); m != nil {
				changed = append(changed, *m)
			}
		}
	case agent.TurnEnded:
		if e.Reason == agent.EndCompleted && s.err != nil {
			// An error came in the turn: not all of it was done, or kept.
			e.Reason = agent.EndFailed
		}
		w.log.Info("turn ended", "session", id, "interrupted", e.Interrupted, "reason", string(e.Reason), "native", e.Native, "took", now.Sub(s.since).Round(time.Millisecond))
		if seq := s.commandSeq; seq != 0 && !e.Interrupted && s.err == nil && len(s.msgs) > 0 && s.msgs[len(s.msgs)-1].Seq == seq &&
			!slices.ContainsFunc(s.markers, func(m model.Marker) bool { return m.AfterSeq == seq }) {
			// The command ran, and said nothing: not even a marker, as
			// "/clear" leaves.
			w.addMarker(id, s, model.Marker{Kind: model.CommandRan, At: now})
		}
		changed = w.endTurn(id, s, e)
		s.info.ActiveAt, s.lastActive = now, now
		w.st.Touch(id, now)
		if e.Reason == agent.EndCompleted && s.info.Import != nil && s.info.NativeID() != "" {
			defer func() { go w.markTurn(id) }()
		}
	case agent.ContextReset:
		// The NativeSessionStarted that follows records the new native
		// session.
		w.log.Info("agent context reset", "session", id)
		w.setContextUsage(s, 0, 0)
		w.keepGoal(id, s, nil)
		s.pause(PausedReset)
		w.addMarker(id, s, model.Marker{Kind: model.Reset, At: now})
	case agent.Compacted:
		w.log.Info("context compacted", "session", id, "trigger", e.Trigger, "before", e.PreTokens, "after", e.PostTokens)
		w.addMarker(id, s, model.Marker{Kind: model.Compaction, Trigger: e.Trigger, PreTokens: e.PreTokens, PostTokens: e.PostTokens, At: now})
	case agent.NotLoggedIn:
		w.log.Warn("agent signed out", "session", id)
		s.needsLogin = true
		if w.loggedOut != nil {
			kind := s.info.Agent
			defer func() { go w.loggedOut(kind) }()
		}
	case agent.Failed:
		w.log.Warn("agent failed", "session", id, "message", e.Message)
		s.err = &Failure{StepAgent, e}
	}
	idx := make([]int, 0, len(touched))
	for i := range touched {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		w.measure(s, i)
		if m := &s.msgs[i]; m.State.Ended() {
			s.streams[m.Seq].finish(m)
			delete(s.streams, m.Seq)
		}
		m := s.msgs[i]
		if i == lateTool {
			w.checkMessageWrite(id, s, m.Seq, w.st.FinishBackgroundTool(id, m))
		} else if touched[i] || m.State.Ended() || now.Sub(s.lastFlush) >= flushEvery {
			w.saveMessage(id, s, m)
			if !m.State.Ended() {
				s.lastFlush = now
			}
		}
		changed = append(changed, m.Clone())
	}
	w.mu.Unlock()
	for _, m := range changed {
		w.notify(Change{SessionID: id, Message: &m})
	}
	if len(changed) == 0 {
		w.notify(Change{SessionID: id})
	}
	switch ev.(type) {
	case agent.TurnEnded, agent.Delivered, agent.SteerFailed, agent.GoalChanged:
		// The turn is over, what was steered into it is settled, or the goal
		// rests.
		w.advance(id)
	}
}

// refuseNative lets go of the session's native session, which another session
// has: two must not go on in one. The session keeps the native sessions it
// had, and where its next is to branch off. A message not recorded yet stays
// in the outbox, or goes back to the queue; a turn under way is cut off, and
// what the Agent did of it is unknown. w.mu is held. It returns the messages
// it changed, and the native session, for the caller to close once w.mu is
// released.
func (w *Workbench) refuseNative(id string, s *session, err *store.ManagedError) ([]model.Message, agent.Session) {
	w.log.Warn("native session of another session refused", "session", id, "other", err.SessionID)
	native := w.detach(id, s)
	var changed []model.Message
	if p := s.sending(); p != nil {
		why := PausedFailed
		p.attempt, p.state, p.err = "", PendingFailed, err
		if p.queued != nil {
			s.giveBack(p)
			why = PausedItem
		}
		w.finishRun(id, s)
		s.halted(why)
	} else {
		changed = w.endTurn(id, s, agent.TurnEnded{Interrupted: true, Reason: agent.EndUnknown})
	}
	// Whoever still hands the turn over finds it settled, as after Stop.
	s.turn, s.handing, s.stopAsked = "", false, false
	s.err = &Failure{StepStart, err}
	return changed, native
}

// setContextUsage updates the session only when the reported counts change.
// The caller holds w.mu.
func (w *Workbench) setContextUsage(s *session, used, size int) {
	if used == s.info.ContextUsed && size == s.info.ContextSize {
		return
	}
	if err := w.st.SetContextUsage(s.info.ID, used, size); err != nil {
		w.log.Warn("saving context usage", "session", s.info.ID, "error", err)
		return
	}
	s.info.ContextUsed, s.info.ContextSize = used, size
}

// item returns the index of the turn's item key, appending m (streaming)
// as a new message, created, when the turn has none. ok is false when it
// could not be stored, or the item has ended. w.mu is held.
func (w *Workbench) item(id string, s *session, key string, m model.Message) (i int, created, ok bool) {
	if i, ok := s.items[key]; ok {
		return i, false, !s.msgs[i].State.Ended()
	}
	m.State, m.TurnID = model.Streaming, s.turnID()
	seq, err := w.st.AppendMessage(id, m)
	if err != nil {
		s.err = &Failure{StepSave, err}
		return 0, false, false
	}
	m.Seq = seq
	s.msgs = append(s.msgs, m)
	w.measure(s, len(s.msgs)-1)
	s.items[key] = len(s.msgs) - 1
	s.lastFlush = w.now()
	return len(s.msgs) - 1, true, true
}

// openItems are the items not ended as a turn begins: an ACP v2 Agent can
// work, and tell of it, with no turn of aibo's, and go on into the next.
// w.mu is held.
func (s *session) openItems() map[string]int {
	open := map[string]int{}
	for key, i := range s.items {
		if !s.msgs[i].State.Ended() {
			open[key] = i
		}
	}
	return open
}

// child runs fn on the tool call parent, running a subagent, to change
// the subagent's messages. w.mu is held.
func (w *Workbench) child(s *session, parent string, now time.Time, touch func(int, bool), fn func(p *model.Message)) {
	i, ok := s.items[itemKey("t", parent)]
	if !ok || s.msgs[i].State.Ended() {
		return
	}
	fn(&s.msgs[i])
	touch(i, false)
}

// childItem returns the subagent's message key in p, adding it.
func childItem(p *model.Message, key string, kind model.MessageKind, now time.Time) *model.Message {
	for i := range p.Children {
		if p.Children[i].AgentID == key {
			return &p.Children[i]
		}
	}
	p.Children = append(p.Children, model.Message{Kind: kind, State: model.Streaming, AgentID: key, CreatedAt: now})
	return &p.Children[len(p.Children)-1]
}

// endTurn ends the running turn as end says, and its messages still
// streaming with it. w.mu is held. It returns the messages it changed.
func (w *Workbench) endTurn(id string, s *session, end agent.TurnEnded) []model.Message {
	state := model.Done
	if end.Interrupted {
		state = model.Interrupted
	}
	var changed []model.Message
	now := w.now()
	for _, i := range s.items {
		m := &s.msgs[i]
		if m.State.Ended() {
			continue
		}
		if m.Tool != nil && m.Tool.Approval.Pending() {
			m.Tool.Approval.Expired = true
		}
		m.State, m.FinishedAt = state, now
		if m.Kind == model.ToolCall && state == model.Done {
			// A tool call the turn ended without: it never finished.
			m.State = model.Interrupted
		}
		if m.Tool != nil && m.Tool.NativeThread != "" && !m.Tool.Done {
			if s.backgroundCommands == nil {
				s.backgroundCommands = make(map[int]bool)
			}
			s.backgroundCommands[i] = true
		}
		for c := range m.Children {
			if ch := &m.Children[c]; !ch.State.Ended() {
				ch.State, ch.FinishedAt = m.State, now
			}
		}
		s.streams[m.Seq].finish(m)
		w.saveMessage(id, s, *m)
		changed = append(changed, m.Clone())
	}
	if m := w.endRecord(id, s, end); m != nil {
		changed = append(changed, *m)
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].Seq < changed[j].Seq })
	if s.running && !s.since.IsZero() {
		w.addMarker(id, s, model.Marker{Kind: model.TurnEnded, Took: now.Sub(s.since), Stopped: state == model.Interrupted, At: now})
	}
	if s.running {
		w.attention(id, s)
		s.turnOver(end.Reason)
	}
	w.finishRun(id, s)
	s.items, s.loose = nil, nil
	s.streams = nil
	return changed
}

// planText is a plan as text, one step a line, for reading and search.
func planText(items []agent.PlanItem) string {
	var b strings.Builder
	for _, it := range items {
		mark := "[ ]"
		switch it.Status {
		case agent.PlanCompleted:
			mark = "[x]"
		case agent.PlanInProgress:
			mark = "[~]"
		}
		fmt.Fprintf(&b, "- %s %s\n", mark, it.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}
