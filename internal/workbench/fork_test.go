package workbench_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// branching is a bench whose fake Agent forks and keeps sessions read-only,
// and answers every turn at once: "re: " and its text.
func branching(t *testing.T, dir string) *bench {
	t.Helper()
	b := open(t, dir, echoes)
	b.fake.Branch(true)
	t.Cleanup(func() { b.Close() })
	return b
}

func echoes(_ context.Context, _ agent.StartOptions, turn agent.Turn, emit func(agent.Event)) {
	words := turn.Text
	if i := strings.LastIndex(words, "</aibo-reference>"); i >= 0 {
		words = strings.TrimSpace(words[i+len("</aibo-reference>"):])
	}
	emit(agent.ReplyDone{ReplyID: "r", Text: "re: " + words})
}

func (b *bench) say(t *testing.T, id, text string) {
	t.Helper()
	if err := b.Send(id, text); err != nil {
		t.Fatal(err)
	}
	b.idle(t, id)
}

func said(ms []model.Message) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Text)
	}
	return strings.Join(out, "|")
}

// A fork has the messages up to the turn, and branches the native session
// off exactly there when it is first sent to. The original stays.
func TestForkFromATurn(t *testing.T) {
	b := branching(t, t.TempDir())
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	b.say(t, s.ID, "two")
	b.say(t, s.ID, "three")
	before, _ := b.Session(s.ID)

	x, err := b.ForkFrom(s.ID, 4, "a fork")
	if err != nil {
		t.Fatal(err)
	}
	if got := said(b.messages(t, x.ID)); got != "one|re: one|two|re: two" {
		t.Errorf("messages = %s", got)
	}
	if x.Title != "a fork" || x.Model != "fake-model" || x.Origin == nil || x.Origin.SessionID != s.ID || x.Origin.Seq != 4 {
		t.Errorf("fork = %+v, origin %+v", x, x.Origin)
	}
	if n := len(b.fake.Starts()); n != 1 {
		t.Errorf("%d native starts before a message", n)
	}
	b.say(t, x.ID, "else")
	starts := b.fake.Starts()
	f := starts[len(starts)-1]
	if f.ResumeID != "" || f.Fork == nil || *f.Fork != (agent.ForkPoint{NativeID: before.NativeID(), Boundary: "end-2"}) {
		t.Errorf("start = %+v, fork %+v", f, f.Fork)
	}
	if got := said(b.messages(t, x.ID)); got != "one|re: one|two|re: two|else|re: else" {
		t.Errorf("after a message: %s", got)
	}
	// Its own native session from then on.
	after, _ := b.Session(x.ID)
	if after.NativeID() == "" || after.NativeID() == before.NativeID() || after.ForkPoint() != nil {
		t.Errorf("native = %v", after.NativeIDs)
	}
	if now, _ := b.Session(s.ID); now.NativeID() != before.NativeID() || said(b.messages(t, s.ID)) != "one|re: one|two|re: two|three|re: three" {
		t.Error("the original changed")
	}
}

// The fork is kept with its history and where it branches off, and works
// once the original is deleted.
func TestForkSurvivesRestartAndDeletion(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	x, err := b.ForkFrom(s.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.DeleteSession(s.ID); err != nil {
		t.Fatal(err)
	}
	b.Close()
	b = branching(t, dir)
	if got, ok := b.Session(x.ID); !ok || got.Origin == nil || *got.Origin != *x.Origin || got.ForkPoint() == nil {
		t.Fatalf("session = %+v", got)
	}
	if got := said(b.messages(t, x.ID)); got != "one|re: one" {
		t.Errorf("messages = %s", got)
	}
	b.say(t, x.ID, "two")
	if f := b.fake.Starts()[0].Fork; f == nil || f.Boundary != "end-1" {
		t.Errorf("fork = %+v", f)
	}
}

// Sent again, a message begins a session from the turn before it, or from
// nothing when it was the first.
func TestEditResend(t *testing.T) {
	b := branching(t, t.TempDir())
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	b.say(t, s.ID, "two")

	x, o, err := b.EditResend(s.ID, 3, "again")
	if err != nil {
		t.Fatal(err)
	}
	if o.Text != "two" || said(b.messages(t, x.ID)) != "one|re: one" || x.Origin.Boundary != "end-1" {
		t.Errorf("again %+v, messages %s, origin %+v", o, said(b.messages(t, x.ID)), x.Origin)
	}
	b.say(t, x.ID, "two, better")
	// The first new turn of a fork can itself be sent again: its context is
	// still the original's.
	y, _, err := b.EditResend(x.ID, 3, "again")
	if err != nil || y.Origin.Boundary != "end-1" || y.Origin.NativeID != x.Origin.NativeID {
		t.Errorf("a fork of the fork: %+v, %v", y.Origin, err)
	}

	first, o, err := b.EditResend(s.ID, 1, "again")
	if err != nil || o.Text != "one" || len(b.messages(t, first.ID)) != 0 || first.ForkPoint() != nil {
		t.Fatalf("the first message: %+v, %+v, %v", first, o, err)
	}
	b.say(t, first.ID, "uno")
	starts := b.fake.Starts()
	if f := starts[len(starts)-1]; f.Fork != nil || f.ResumeID != "" {
		t.Errorf("not an empty context: %+v", f)
	}
	if got := said(b.messages(t, first.ID)); got != "uno|re: uno" {
		t.Errorf("messages = %s", got)
	}
}

// Where the end of a turn is not certain, no fork is offered.
func TestForkOnlyWhereCertain(t *testing.T) {
	b := branching(t, t.TempDir())
	_, s := newSession(t, b)
	b.say(t, s.ID, "one") // 1, 2
	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndLimited})
	b.say(t, s.ID, "two") // 3, 4
	b.fake.EndTurnsWith(agent.TurnEnded{Reason: agent.EndCompleted})
	b.say(t, s.ID, "three") // 5, 6
	if err := b.Compact(s.ID); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	b.say(t, s.ID, "four") // 7, 8

	br, err := b.Branches(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for seq, want := range map[int]error{2: workbench.ErrForkCompacted, 4: workbench.ErrNoForkPoint, 6: workbench.ErrForkCompacted, 8: nil} {
		if got, ok := br.Fork[seq]; !ok || !errors.Is(got, want) {
			t.Errorf("fork after #%d: %v, want %v", seq, got, want)
		}
		if _, err := b.ForkFrom(s.ID, seq, ""); !errors.Is(err, want) {
			t.Errorf("ForkFrom #%d: %v, want %v", seq, err, want)
		}
	}
	for seq, want := range map[int]error{1: nil, 3: workbench.ErrForkCompacted, 5: workbench.ErrNoForkPoint, 7: workbench.ErrForkCompacted} {
		if got, ok := br.Edit[seq]; !ok || !errors.Is(got, want) {
			t.Errorf("edit #%d: %v, want %v", seq, got, want)
		}
	}
	if _, err := b.ForkFrom(s.ID, 7, ""); !errors.Is(err, workbench.ErrNoForkPoint) {
		t.Errorf("in the middle of a turn: %v", err)
	}
	// An Agent that cannot fork still starts anew from the first message.
	b.fake.Branch(false)
	if br, _ = b.Branches(s.ID); !errors.Is(br.Fork[8], workbench.ErrCannotFork) || br.Edit[1] != nil {
		t.Errorf("without forks: %v, %v", br.Fork[8], br.Edit[1])
	}
}

// After the context was reset, a message starts from an empty one, not from
// the turn before the reset.
func TestEditResendAfterAReset(t *testing.T) {
	dir := t.TempDir()
	b := branching(t, dir)
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	b.Close()
	b = branching(t, dir)
	b.fake.FailResumes("gone")
	if err := b.Send(s.ID, "two"); !errors.Is(err, agent.ErrResumeFailed) {
		t.Fatal(err)
	}
	if err := b.Recover(s.ID, workbench.Fresh); err != nil {
		t.Fatal(err)
	}
	b.say(t, s.ID, "two")
	x, _, err := b.EditResend(s.ID, 3, "")
	if err != nil || x.ForkPoint() != nil || said(b.messages(t, x.ID)) != "one|re: one" {
		t.Fatalf("%+v, %v", x.Origin, err)
	}
	if ms := b.Markers(x.ID); len(ms) != 1 || ms[0].Kind != model.Reset {
		t.Errorf("markers = %+v", ms)
	}
	// After the turn before it, the fork is of the old native session, and
	// the reset is not of it.
	y, err := b.ForkFrom(s.ID, 2, "")
	if err != nil || y.ForkPoint() == nil || len(b.Markers(y.ID)) != 0 {
		t.Errorf("%+v, %v, markers %+v", y.Origin, err, b.Markers(y.ID))
	}
}

// A fork that the Agent cannot make waits for the user, as a session that
// cannot be resumed does; the original goes on.
func TestForkFails(t *testing.T) {
	b := branching(t, t.TempDir())
	_, s := newSession(t, b)
	b.say(t, s.ID, "one")
	x, err := b.ForkFrom(s.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	b.fake.FailResumes("no such message")
	if err := b.Send(x.ID, "two"); !errors.Is(err, agent.ErrResumeFailed) {
		t.Fatalf("Send = %v", err)
	}
	if b.Status(x.ID).ResumeFailed == nil || b.Status(s.ID).ResumeFailed != nil {
		t.Error("the wrong session needs recovery")
	}
	if err := b.Recover(x.ID, workbench.Fresh); err != nil {
		t.Fatal(err)
	}
	b.say(t, x.ID, "two")
	starts := b.fake.Starts()
	if f := starts[len(starts)-1]; f.Fork != nil || f.ResumeID != "" {
		t.Errorf("start = %+v", f)
	}
	b.fake.FailResumes("")
	b.say(t, s.ID, "on")
}

// The Agent of a fork reads the references of its history by the names the
// briefs gave them, and those of a message sent again by new ones.
func TestForkKeepsReferences(t *testing.T) {
	b := branching(t, t.TempDir())
	ws, s := newSession(t, b)
	other, err := b.NewSession(ws.ID, fake.Kind, "")
	if err != nil {
		t.Fatal(err)
	}
	b.say(t, other.ID, "the secret")
	r, err := b.ReferenceSession(other.ID, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.say(t, s.ID, "read it")

	read := func(id, ref string) string {
		t.Helper()
		starts := b.fake.Starts()
		out, isErr, err := fake.CallTool(t.Context(), starts[len(starts)-1].MCP, "read_reference", map[string]any{"ref_id": ref})
		if err != nil || isErr {
			t.Errorf("reading %s in %s: %s %v", ref, id, out, err)
		}
		return out
	}
	x, err := b.ForkFrom(s.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// Whatever becomes of the original.
	if err := b.DeleteSession(s.ID); err != nil {
		t.Fatal(err)
	}
	b.say(t, x.ID, "again")
	if out := read(x.ID, r.ID); !strings.Contains(out, "the secret") {
		t.Errorf("read %q", out)
	}
	mine := b.messages(t, x.ID)[0].Refs
	if len(mine) != 1 || mine[0] == r.ID {
		t.Fatalf("refs = %v", mine)
	}
	if c, _ := b.Reference(mine[0]); len(c.Reads) != 1 || c.TargetID != x.ID {
		t.Errorf("the copy = %+v", c)
	}

	y, o, err := b.EditResend(x.ID, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	drafts := b.Drafts(y.ID)
	if len(drafts) != 1 || o.Text != "read it" || strings.Contains(drafts[0].Brief, r.ID) || !strings.Contains(drafts[0].Brief, drafts[0].ID) {
		t.Fatalf("%+v, drafts %+v", o, drafts)
	}
	b.say(t, y.ID, o.Text)
	if out := read(y.ID, drafts[0].ID); !strings.Contains(out, "the secret") {
		t.Errorf("read %q", out)
	}
}

// Images go with the history and the message, as the new session's own.
func TestForkCopiesImages(t *testing.T) {
	b := branching(t, t.TempDir())
	_, s := newSession(t, b)
	a, err := b.AttachImage(s.ID, "a.png", pngOf(t, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SendMessage(s.ID, workbench.Outgoing{Text: "look", Attachments: []model.Attachment{a}}); err != nil {
		t.Fatal(err)
	}
	b.idle(t, s.ID)
	x, o, err := b.EditResend(s.ID, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.DeleteSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.SendMessage(x.ID, o); err != nil {
		t.Fatal(err)
	}
	b.idle(t, x.ID)
	if m := b.messages(t, x.ID)[0]; len(m.Attachments) != 1 || !strings.HasPrefix(m.Attachments[0].File, x.ID+"/") {
		t.Errorf("message = %+v", m)
	}
}

// Neither the queue nor the composer's draft is copied, nor what the user
// allowed; the settings are.
func TestForkLeavesTheQueue(t *testing.T) {
	sc := newScript()
	b := open(t, t.TempDir(), sc.respond)
	defer b.Close()
	b.fake.Branch(true)
	_, s := newSession(t, b)
	if err := b.SetMode(s.ID, fake.ModeEdits); err != nil {
		t.Fatal(err)
	}
	b.Send(s.ID, "one")
	sc.emit(agent.ReplyDone{ReplyID: "r", Text: "ok"})
	sc.endTurn()
	b.idle(t, s.ID)
	b.Send(s.ID, "two")
	if err := b.QueueMessage(s.ID, workbench.Outgoing{Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	// While the original works.
	x, err := b.ForkFrom(s.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Queue(x.ID).Items) != 0 || len(b.Queue(s.ID).Items) != 1 || x.Mode != fake.ModeEdits || !b.Status(s.ID).Running {
		t.Errorf("fork %+v, queues %d and %d", x, len(b.Queue(x.ID).Items), len(b.Queue(s.ID).Items))
	}
	sc.endTurn()
	b.waitFor(t, "the queued turn", func() bool { return len(b.Queue(s.ID).Items) == 0 })
	sc.endTurn()
	b.idle(t, s.ID)
}
