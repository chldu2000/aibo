package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
	"github.com/chldu2000/aibo/internal/store"
)

// Comparing an imported session with its native session, which the user may
// have gone on with elsewhere. The session's mark (model.HistoryMark) is up to
// where it holds the native history. It moves on when a turn of aibo's
// completed, and when something is appended, and only to where every message
// before it is accounted for.

var (
	// ErrHistoryUnbound: the session was not imported, is a snapshot, or has no
	// native session now. There is nothing to compare it with.
	ErrHistoryUnbound = errors.New("the session has no imported native session to compare with")
	// ErrHistoryUnlocated: the messages aibo has since the boundary, or one that
	// changed before it, are not found in the native history.
	ErrHistoryUnlocated = errors.New("the session's messages cannot be located in the native history")
)

// HistoryCheckOutcome is what comparing a session with its native one found.
type HistoryCheckOutcome string

const (
	// HistoryCurrent: the session holds all of the native history.
	HistoryCurrent HistoryCheckOutcome = "current"
	// HistoryAdded: the native history goes on after what the session holds
	// (AppendHistory).
	HistoryAdded HistoryCheckOutcome = "added"
	// HistoryConflict: the session is not known to be the start of the native
	// history. Nothing can be appended (SnapshotHistory, ContinueHistory).
	HistoryConflict HistoryCheckOutcome = "conflict"
	// HistoryUnreadable: the native history could not be read. Trying again may
	// do (ContinueHistory).
	HistoryUnreadable HistoryCheckOutcome = "unreadable"
)

// HistoryCheck is a session compared with its native session at one moment. It
// is not to be changed.
type HistoryCheck struct {
	SessionID, NativeID string
	Outcome             HistoryCheckOutcome
	// Err is why there is a conflict (ErrHistoryRewritten, ErrHistoryShortened,
	// ErrHistoryRules, ErrHistoryUnlocated), or why it is unreadable.
	Err error

	// What follows is empty when it is unreadable.

	// Session is the native session as its source tells it. Support tells with
	// Resume whether the Agent can still continue it.
	Session  agent.HistorySession
	Support  agent.HistorySupport
	Version  agent.HistoryVersion
	Boundary HistoryBoundary
	// Head and Tail are the first and the last of Total messages, all in Head
	// when they are few: the new ones, or in a conflict the whole native
	// history's, which a snapshot would hold. They have the native numbers.
	Head, Tail []model.Message
	Total      int
	// Updated counts the messages the session has that changed, as a tool call
	// whose result came later.
	Updated int
	// Markers, Gaps and Summaries are of the same part as the messages.
	Markers   []model.Marker
	Gaps      []HistoryGapAt
	Summaries []HistorySummary

	mark model.HistoryMark // compared with
}

// CheckHistory reads the native session of an imported session, also one that
// can only be read, and compares the two. It waits for the Agent: call it from
// a goroutine of its own. It changes no message.
//
// An error says that they were not compared, as ErrTurnRunning,
// ErrHistoryRunning and agent.ErrHistoryChanging, or agent.ErrNotLoggedIn.
func (w *Workbench) CheckHistory(ctx context.Context, id string) (*HistoryCheck, error) {
	return w.compareNative(ctx, id, checkAsked, nil)
}

// checkMoment is when a session is compared, which says what may be under way.
type checkMoment int

const (
	checkAsked    checkMoment = iota // by the user, while it is idle
	checkResuming                    // before its native session is resumed, for a turn or not
	checkEnded                       // after a turn of aibo's completed
)

// boundHistory is a session with the reading it was compared with.
type boundHistory struct {
	s       *session
	check   *HistoryCheck
	reading *historyReading // nil when unreadable
	tail    HistoryTail     // what is new, when something is
	// from is the session's mark as stored, to where it can move because of
	// messages the session has already: the same when it cannot.
	from, to model.HistoryMark
}

// compareNative reads the session's native session and compares the two. use,
// when not nil, is given the comparison with w.mu still held: neither the
// session nor its mark can change before it is done. Its error is
// compareNative's, and leaves the mark where it was.
func (w *Workbench) compareNative(ctx context.Context, id string, when checkMoment, use func(*boundHistory) error) (*HistoryCheck, error) {
	var c *HistoryCheck
	err := errWorkbenchClosing
	w.whileOpen(ctx, func(ctx context.Context) { c, err = w.compareOpen(ctx, id, when, use) })
	switch {
	case err != nil:
		w.log.Info("native history not compared", "session", id, "error", err.Error())
	case c.Err != nil:
		w.log.Warn("native history compared", "session", id, "outcome", string(c.Outcome), "error", c.Err.Error())
	default:
		w.log.Info("native history compared", "session", id, "outcome", string(c.Outcome), "messages", c.Total, "updated", c.Updated)
	}
	return c, err
}

func (w *Workbench) compareOpen(ctx context.Context, id string, when checkMoment, use func(*boundHistory) error) (*HistoryCheck, error) {
	w.mu.Lock()
	s := w.sessions[id]
	if err := w.canCompare(s, when); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	info := s.info
	w.mu.Unlock()

	h, err := w.readHistory(ctx, info.WorkspaceID, info.Agent, info.NativeID())

	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err() // also when canceled while waiting for w.mu
	}
	if w.sessions[id] != s {
		return nil, ErrNoSuchSession
	}
	if err := w.canCompare(s, when); err != nil {
		return nil, err
	}
	if s.info.NativeID() != info.NativeID() {
		return nil, ErrHistoryStale
	}
	if err == nil {
		err = w.historyHolds(h.source)
	}
	b := &boundHistory{s: s, check: &HistoryCheck{SessionID: id, NativeID: info.NativeID()}}
	switch {
	case err != nil && notHistory(err):
		return nil, err
	case err != nil:
		b.check.Outcome, b.check.Err = HistoryUnreadable, err
	case h.session.Activity == agent.HistoryRunning:
		return nil, ErrHistoryRunning
	default:
		if err := w.compare(b, h, when == checkEnded); err != nil {
			return nil, err
		}
	}
	// Nothing was written so far. Comparing may have taken a while.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if use != nil {
		if err := use(b); err != nil {
			return nil, err
		}
	}
	if b.to != b.from {
		if err := w.st.SetHistoryMark(id, b.from, b.to); errors.Is(err, store.ErrHistoryMoved) {
			return nil, ErrHistoryStale // by another process
		} else if err != nil {
			return nil, err
		}
	}
	return b.check, nil
}

// canCompare is why the session cannot be compared now, or nil. w.mu is held.
func (w *Workbench) canCompare(s *session, when checkMoment) error {
	switch {
	case s == nil:
		return ErrNoSuchSession
	case w.closing:
		return errWorkbenchClosing
	case s.info.Import == nil || s.info.NativeID() == "":
		return ErrHistoryUnbound
	case when == checkResuming:
		return nil // the turn that resumes it waits for this
	case s.busy():
		return ErrTurnRunning
	case when == checkEnded:
		return nil
	case s.handing || s.starting != nil || s.modelChanging || len(s.openItems()) > 0:
		return ErrTurnRunning
	}
	return nil
}

// notHistory reports whether a reading failed for a reason that says nothing of
// the native history, and that going on without it would not get around.
func notHistory(err error) bool {
	return slices.ContainsFunc([]error{ErrNoSuchWorkspace, ErrWorkspaceMissing, ErrUnknownAgent, errWorkbenchClosing, agent.ErrNotLoggedIn, agent.ErrHistoryChanging},
		func(target error) bool { return errors.Is(err, target) })
}

// compare finds what the session holds of a reading, and what is new after it.
// What it holds beyond its mark, of turns after which the mark was not moved,
// is where the mark can move to (b.to). It writes nothing. w.mu is held.
func (w *Workbench) compare(b *boundHistory, h *historyReading, ended bool) error {
	s, c, t := b.s, b.check, h.timeline
	if err := w.load(c.SessionID, s); err != nil {
		return err
	}
	mark, err := w.st.HistoryMark(c.SessionID)
	if err != nil {
		return err
	}
	b.reading, b.from, b.to, c.mark = h, mark, mark, mark
	c.Session, c.Support, c.Version, c.Boundary = h.session, h.support, h.version, t.Boundary
	held, err := w.heldIn(s, t, mark, ended)
	if err != nil {
		c.conflict(err, t)
		return nil
	}
	to := model.HistoryMark{NativeID: c.NativeID, Boundary: string(boundaryOf(t.points[:held])), LastSeq: s.msgs[len(s.msgs)-1].Seq}
	if to.NativeID == mark.NativeID && to.Boundary == mark.Boundary && to.LastSeq == mark.LastSeq {
		to = mark
	} else if held == len(t.points) {
		to.Version = h.version // else it is of more than the mark
	}
	if b.tail, err = t.Since(HistoryBoundary(to.Boundary)); err != nil {
		return err
	}
	n := b.tail
	added := len(n.Messages)+len(n.Updated)+len(n.Markers)+len(n.Gaps)+len(n.Summaries) > 0
	if added && (s.unplaced == t.Boundary || len(n.Updated) > 0 && slices.ContainsFunc(s.markers, func(m model.Marker) bool { return m.Kind == model.RolledBack })) {
		// Gone back over, native numbers may have been given twice.
		c.conflict(ErrHistoryUnlocated, t)
		return nil
	}
	b.to, c.mark = to, to
	if !added {
		c.Outcome = HistoryCurrent
		return nil
	}
	c.Outcome = HistoryAdded
	c.show(n.Messages, n.Markers, n.Gaps, n.Summaries)
	c.Updated = len(n.Updated)
	return nil
}

func (c *HistoryCheck) conflict(why error, t HistoryTimeline) {
	c.Outcome, c.Err = HistoryConflict, why
	c.show(t.Messages, t.Markers, t.Gaps, t.Summaries)
}

func (c *HistoryCheck) show(ms []model.Message, markers []model.Marker, gaps []HistoryGapAt, summaries []HistorySummary) {
	// Cloned, or they would keep the whole history in memory.
	if c.Total = len(ms); c.Total <= 2*previewEnds {
		c.Head = slices.Clone(ms)
	} else {
		c.Head, c.Tail = slices.Clone(ms[:previewEnds]), slices.Clone(ms[c.Total-previewEnds:])
	}
	c.Markers, c.Gaps, c.Summaries = slices.Clone(markers), slices.Clone(gaps), slices.Clone(summaries)
}

// heldIn is how many items of the native history t the session holds, or why
// that cannot be told. The session is loaded, w.mu held.
func (w *Workbench) heldIn(s *session, t HistoryTimeline, mark model.HistoryMark, ended bool) (int, error) {
	from, after := 0, 0
	if mark.NativeID == s.info.NativeID() && !s.left(mark.LastSeq) {
		b := HistoryBoundary(mark.Boundary)
		if _, err := t.Since(b); err != nil {
			return 0, err
		}
		from, _, _ = b.parse()
		after = mark.LastSeq
	} else {
		// Another native session took over, or this one went back to before the
		// mark: all that is in the context must be there from the start.
		for _, m := range s.markers {
			if m.Kind == model.Reset {
				after = m.AfterSeq
			}
		}
	}
	end, ok := t.past(from, w.ownMessages(s, after), ended)
	if !ok || end == 0 {
		return 0, ErrHistoryUnlocated
	}
	return end, nil
}

// ownMessage is a message of a session's, to be found in its native history.
type ownMessage struct {
	user bool
	text string // squeezed
	// more is set for a user message the Agent got with more after it, as the
	// files mentioned; command is the one it invoked, which sources write in
	// their own ways, squeezed.
	more    bool
	command string
	// cut is set for one cut off, whose end the native history may lack. It must
	// not have more: the session does not hold that.
	cut bool
}

// ownMessages are the session's messages after a number that its Agent has: not
// those gone back over, nor those that certainly did not arrive. The session is
// loaded, w.mu held.
func (w *Workbench) ownMessages(s *session, after int) []ownMessage {
	var out []ownMessage
	for _, m := range s.msgs {
		if m.Seq <= after || s.left(m.Seq) || m.Kind == model.UserMessage && m.Delivery == model.DeliveryFailed {
			continue
		}
		own := ownMessage{cut: m.State == model.Interrupted}
		switch m.Kind {
		case model.UserMessage:
			var briefs []string
			for _, id := range m.Refs {
				if r := w.refs[id]; r != nil {
					briefs = append(briefs, r.Brief)
				}
			}
			own.user, own.text, own.more = true, squeeze(refs.TurnText(briefs, m.Text)), len(m.Mentions) > 0
			if m.Command != nil {
				own.command = squeeze(m.Command.Name)
			}
		case model.AgentReply:
			own.text = squeeze(m.Text)
		}
		out = append(out, own)
	}
	return out
}

// is reports whether m, a user message of the native history, is this one.
func (o ownMessage) is(m model.Message) bool {
	got := squeeze(m.Text)
	switch {
	case o.command != "":
		return strings.Contains(got, o.command) && strings.Contains(got, o.text)
	case o.more:
		return strings.HasPrefix(got, o.text)
	}
	return got == o.text
}

// squeeze leaves out the space, which running and in its record an Agent may
// put otherwise, as between the parts of a reply.
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// past is how many items of the history there are up to the end of own, which
// must come right after the first from items. ended says that a turn of own's
// just ended: with no message after it, all there is belongs to it, as a
// compaction.
//
// What came for a message from before from, as a late result, is never among
// them: the session does not have it yet. When it is between own's messages no
// boundary parts the two, and own is not located.
func (t HistoryTimeline) past(from int, own []ownMessage, ended bool) (int, bool) {
	before := 0
	if from > 0 {
		before = t.points[from-1].messages
	}
	n, ok := covered(own, t.Messages[before:])
	if !ok {
		return 0, false
	}
	end := from
	if n > 0 {
		for t.points[end].messages < before+n {
			end++
		}
		end++
	}
	late := func(p historyPoint) bool { return p.seq > 0 && p.seq <= before }
	if slices.ContainsFunc(t.points[from:end], late) {
		return 0, false
	}
	if ended && before+n == len(t.Messages) && !slices.ContainsFunc(t.points[end:], late) {
		return len(t.points), true
	}
	if n == 0 {
		return from, true
	}
	// The results of its tool calls. A marker or a gap may be another's.
	for end < len(t.points) {
		p, q := t.points[end-1], t.points[end]
		if late(q) || q.messages != p.messages || q.markers != p.markers || q.gaps != p.gaps || q.summaries != p.summaries {
			break
		}
		end++
	}
	return end, true
}

// covered is how many of the native messages own accounts for, and whether it
// is found at their start. The user's messages must be the same, one by one,
// and what the Agent said after each: how that is split into replies, and which
// tool calls are told, differs between a running Agent and its record. Of a
// reply cut off the record may have less, never more. What another client adds
// begins with a message of the user's.
func covered(own []ownMessage, native []model.Message) (int, bool) {
	if len(own) == 0 {
		return 0, true
	}
	i, k := 0, 0
	for {
		var mine, theirs strings.Builder
		cut := false
		for ; i < len(own) && !own[i].user; i++ {
			mine.WriteString(own[i].text)
			cut = cut || own[i].cut
		}
		for ; k < len(native) && native[k].Kind != model.UserMessage; k++ {
			if native[k].Kind == model.AgentReply {
				theirs.WriteString(squeeze(native[k].Text))
			}
		}
		a, b := mine.String(), theirs.String()
		if a != b && !(cut && strings.HasPrefix(a, b)) {
			return 0, false
		}
		if i == len(own) {
			return k, true
		}
		if k == len(native) || !own[i].is(native[k]) {
			return 0, false
		}
		i, k = i+1, k+1
	}
}
