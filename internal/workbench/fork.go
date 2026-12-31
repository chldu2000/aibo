package workbench

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// Forks: a new session that goes on from the end of a turn of another, and
// a message sent again, changed, in such a session.
//
// The history is copied at once. The native session branches off when the
// fork's first message starts it (model.Session.ForkPoint): the Agent keeps
// the context of the original, which nothing here touches. Only where the
// Agent itself told that a turn ended can a fork begin, never near it.

// Why a session cannot be forked after a turn, which the shell words.
var (
	// ErrCannotFork: the Agent does not fork native sessions at turns.
	ErrCannotFork = errors.New("the Agent cannot fork its sessions at a turn")
	// ErrNoForkPoint: the turn did not complete, or its Agent did not tell
	// where it ended.
	ErrNoForkPoint = errors.New("where the turn ended in the Agent's context is not known")
	// ErrForkCompacted: the Agent compacted that context since.
	ErrForkCompacted = errors.New("the context was compacted after the turn")
)

// Branches are the places of a session where it can be forked, by the
// messages that offer it: nil where it can, or why it cannot.
type Branches struct {
	// Fork has each ended turn's last message.
	Fork map[int]error
	// Edit has the user message that began each turn: a fork from before
	// it, for the message to be sent again.
	Edit map[int]error
	// Back has the same messages: the session itself can go back to before
	// it, its context, its files or both (PreviewRollback).
	Back map[int]error
}

// Branches returns where a session can be forked.
func (w *Workbench) Branches(id string) (Branches, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok {
		return Branches{}, ErrNoSuchSession
	}
	spans, err := w.spans(id, s)
	if err != nil {
		return Branches{}, err
	}
	b := Branches{Fork: map[int]error{}, Edit: map[int]error{}, Back: map[int]error{}}
	for i, sp := range spans {
		if sp.last != 0 && !sp.turn.EndedAt.IsZero() {
			b.Fork[sp.last] = w.forksAfter(s, sp)
		}
		if sp.user != 0 {
			_, _, err := w.beforeTurn(s, spans, i)
			b.Edit[sp.user] = err
			if s.checkpoint(sp) != "" {
				err = nil
			}
			b.Back[sp.user] = err
		}
	}
	return b, nil
}

// turnSpan is a turn with the numbers of its messages, zero for none: its
// first and last, and the user's that began it.
type turnSpan struct {
	turn              model.Turn
	first, last, user int
}

// spans are the session's turns in order. w.mu is held.
func (w *Workbench) spans(id string, s *session) ([]turnSpan, error) {
	if err := w.load(id, s); err != nil {
		return nil, err
	}
	turns, err := w.st.Turns(id)
	if err != nil {
		return nil, err
	}
	out := make([]turnSpan, len(turns))
	at := make(map[string]int, len(turns))
	for i, t := range turns {
		out[i].turn, at[t.ID] = t, i
	}
	for _, m := range s.msgs {
		i, ok := at[m.TurnID]
		if !ok {
			continue
		}
		sp := &out[i]
		if sp.first == 0 {
			sp.first = m.Seq
		}
		sp.last = m.Seq
		if sp.user == 0 && m.Kind == model.UserMessage && !m.Steered && !m.Appended {
			sp.user = m.Seq
		}
	}
	return out, nil
}

// forksAfter is why no fork can begin right after a turn, or nil. w.mu is
// held.
func (w *Workbench) forksAfter(s *session, sp turnSpan) error {
	switch {
	case s.info.Temporary || !agent.CanFork(w.agent(s.info.Agent)):
		return ErrCannotFork
	case s.left(sp.last):
		return ErrRolledBack
	case !sp.turn.Succeeded() || sp.turn.NativeSession == "" || sp.turn.Boundary == "":
		return ErrNoForkPoint
	}
	for _, m := range s.standing() {
		if m.AfterSeq < sp.last {
			continue
		}
		if m.Kind == model.Reset {
			break // what follows is another native session's
		}
		if m.Kind == model.Compaction {
			return ErrForkCompacted
		}
	}
	return nil
}

// beforeTurn is where a fork from before the turn i begins: after the turn
// it returns, whose native session it forks unless fresh, when the turn
// began with an empty context. w.mu is held.
func (w *Workbench) beforeTurn(s *session, spans []turnSpan, i int) (last turnSpan, fresh bool, err error) {
	if s.info.Temporary {
		return turnSpan{}, false, ErrCannotFork
	}
	if s.left(spans[i].first) {
		return turnSpan{}, false, ErrRolledBack
	}
	// The last turn before with messages, of those not gone back over; one
	// without, as compacting, left a marker.
	for j := i - 1; j >= 0 && last.last == 0; j-- {
		if !s.left(spans[j].last) {
			last = spans[j]
		}
	}
	if last.last == 0 {
		first := slices.IndexFunc(s.msgs, func(m model.Message) bool { return !s.left(m.Seq) })
		if first < 0 || s.msgs[first].Seq != spans[i].first {
			return turnSpan{}, false, ErrNoForkPoint // from before turns were kept
		}
		return turnSpan{}, true, nil
	}
	for _, m := range s.standing() {
		if m.AfterSeq < last.last || m.AfterSeq >= spans[i].first {
			continue
		}
		switch m.Kind {
		case model.Reset:
			fresh = true
		case model.Compaction:
			return turnSpan{}, false, ErrForkCompacted
		}
	}
	if fresh {
		return last, true, nil
	}
	return last, false, w.forksAfter(s, last)
}

// ForkFrom makes a session that goes on from the end of the turn whose last
// message is seq, called title. The new session has the messages up to
// there, with the references they delivered, and the settings, but not the
// rules, the queue or the composer's draft. It works in the same workspace:
// both sessions change the same files.
func (w *Workbench) ForkFrom(id string, seq int, title string) (model.Session, error) {
	x, _, err := w.fork(id, title, func(s *session, spans []turnSpan) (forkPlan, error) {
		for _, sp := range spans {
			if sp.last == seq && !sp.turn.EndedAt.IsZero() {
				return forkPlan{upTo: seq, after: sp.turn}, w.forksAfter(s, sp)
			}
		}
		return forkPlan{}, ErrNoForkPoint
	})
	return x, err
}

// EditResend makes a session from before the turn that the user message seq
// began, called title, and returns it with the message for its composer,
// whose references are drafted there. The first message, or the first after
// the context was reset, starts from an empty context.
func (w *Workbench) EditResend(id string, seq int, title string) (model.Session, Outgoing, error) {
	return w.fork(id, title, func(s *session, spans []turnSpan) (forkPlan, error) {
		for i, sp := range spans {
			if sp.user != seq {
				continue
			}
			last, fresh, err := w.beforeTurn(s, spans, i)
			p := forkPlan{upTo: last.last, again: seq}
			if !fresh {
				p.after = last.turn
			}
			return p, err
		}
		return forkPlan{}, ErrNoForkPoint
	})
}

// forkPlan is where a fork begins: after the message upTo, 0 for none, in
// the context the turn after left, a zero one for an empty context; and the
// message to send again, 0 for none.
type forkPlan struct {
	upTo  int
	after model.Turn
	again int
}

func (w *Workbench) fork(id, title string, plan func(*session, []turnSpan) (forkPlan, error)) (model.Session, Outgoing, error) {
	fail := func(err error) (model.Session, Outgoing, error) { return model.Session{}, Outgoing{}, err }
	w.mu.Lock()
	s, ok := w.sessions[id]
	switch {
	case !ok:
		w.mu.Unlock()
		return fail(ErrNoSuchSession)
	case w.closing:
		w.mu.Unlock()
		return fail(errWorkbenchClosing)
	}
	if ws, ok := w.workspace(s.info.WorkspaceID); !ok || ws.Removed {
		w.mu.Unlock()
		return fail(ErrNoSuchWorkspace)
	}
	spans, err := w.spans(id, s)
	if err != nil {
		w.mu.Unlock()
		return fail(err)
	}
	p, err := plan(s, spans)
	if err != nil {
		w.mu.Unlock()
		return fail(err)
	}
	now, src := w.now(), s.info
	x := model.Session{ID: newID("s_"), WorkspaceID: src.WorkspaceID, Agent: src.Agent, Model: src.Model, Effort: src.Effort, Mode: src.Mode,
		CollaborationMode: src.CollaborationMode, Title: title, TitleManual: title != "", CreatedAt: now, ActiveAt: now,
		ReadDirs: append([]string(nil), src.ReadDirs...),
		Origin: &model.Origin{Kind: model.Forked, SessionID: id, Title: src.Title, Agent: src.Agent, Seq: p.upTo,
			NativeID: p.after.NativeSession, Boundary: p.after.Boundary}}
	h := w.historyFor(x.ID, id, s, spans, p)
	var again Outgoing
	var drafts []model.Reference
	if p.again != 0 {
		again, drafts = w.composedAgain(x.ID, id, s, p.again)
	}
	w.mu.Unlock()

	// The images are the new session's own: it outlives the original.
	if err = w.copyAttachments(x.ID, h.Messages, again.Attachments); err == nil {
		err = w.addFork(x, h, drafts)
	}
	if err != nil {
		w.st.DeleteSession(x.ID) // what was copied
		return fail(err)
	}
	w.log.Info("session forked", "session", id, "fork", x.ID, "up_to", p.upTo, "again", p.again != 0, "native", x.Origin.NativeID != "")
	w.notify(Change{SessionID: x.ID})
	return x, again, nil
}

// addFork stores a fork and makes it one of the sessions.
func (w *Workbench) addFork(x model.Session, h store.History, drafts []model.Reference) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closing {
		return errWorkbenchClosing
	}
	if err := w.st.CreateFork(x, h); err != nil {
		return err
	}
	for _, r := range drafts {
		if err := w.st.AddReference(r); err != nil {
			return err
		}
	}
	for _, r := range append(h.Refs, drafts...) {
		w.refs[r.ID] = &r
	}
	w.sessions[x.ID] = &session{info: x}
	return nil
}

// historyFor copies the messages of s up to p.upTo for the session to. w.mu
// is held.
func (w *Workbench) historyFor(to, from string, s *session, spans []turnSpan, p forkPlan) store.History {
	var h store.History
	turns := map[string]string{}
	for _, sp := range spans {
		if sp.last != 0 && sp.last <= p.upTo {
			t := sp.turn
			t.ID = newID("t_")
			turns[sp.turn.ID] = t.ID
			h.Turns = append(h.Turns, t)
		}
	}
	for _, m := range s.msgs {
		if m.Seq > p.upTo {
			break
		}
		m = m.Clone()
		if m.TurnID != "" {
			m.TurnID = turns[m.TurnID]
		}
		for i, rid := range m.Refs {
			if r, ok := w.refs[rid]; ok {
				c := copyReference(*r, from, to)
				c.OriginID, c.MessageSeq = r.Name(), m.Seq
				m.Refs[i] = c.ID
				h.Refs = append(h.Refs, c)
			}
		}
		h.Messages = append(h.Messages, m)
	}
	for _, list := range [][]model.Marker{s.markers, s.turns} {
		for _, m := range list {
			// Right after the last message, a reset or a compaction is of what
			// the fork leaves out, unless it starts from that empty context.
			after := m.AfterSeq == p.upTo && (m.Kind == model.Reset || m.Kind == model.Compaction || m.Kind == model.FilesRestored)
			if p.upTo != 0 && m.AfterSeq <= p.upTo && (!after || p.after.ID == "") {
				h.Markers = append(h.Markers, m)
			}
		}
	}
	return h
}

// copyReference copies a reference the session from received for the
// session to. One of from to itself, as Recover makes, is of its copy in to.
func copyReference(r model.Reference, from, to string) model.Reference {
	r.ID, r.TargetID, r.Reads = newID("ref_"), to, nil
	if r.SourceID == from {
		r.SourceID = to
	}
	return r
}

// composedAgain is the user message seq of s as the composer of the session
// to takes it, with its references as drafts. w.mu is held.
func (w *Workbench) composedAgain(to, from string, s *session, seq int) (Outgoing, []model.Reference) {
	var o Outgoing
	var drafts []model.Reference
	for _, m := range s.msgs {
		if m.Seq != seq {
			continue
		}
		m = m.Clone()
		o = Outgoing{Text: m.Text, Mentions: m.Mentions, Attachments: m.Attachments}
		if m.Command != nil {
			o.Command = m.Command.Name
		}
		for i, rid := range m.Refs {
			r, ok := w.refs[rid]
			if !ok {
				continue
			}
			c := copyReference(*r, from, to)
			// Given anew, it has a name of its own. They keep their order.
			c.Brief = strings.ReplaceAll(r.Brief, r.Name(), c.ID)
			c.OriginID, c.State, c.MessageSeq = "", model.Draft, 0
			c.CreatedAt = w.now().Add(time.Duration(i) * time.Millisecond)
			drafts = append(drafts, c)
		}
	}
	return o, drafts
}

// copyAttachments gives the session to its own copies of the images the
// messages, and more, carry, renaming them in place. One already gone stays
// named as it was.
func (w *Workbench) copyAttachments(to string, msgs []model.Message, more []model.Attachment) error {
	lists := [][]model.Attachment{more}
	for _, m := range msgs {
		lists = append(lists, m.Attachments)
	}
	for _, as := range lists {
		for i := range as {
			file, err := w.st.CopyAttachment(as[i].File, to)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			as[i].File = file
		}
	}
	return nil
}
