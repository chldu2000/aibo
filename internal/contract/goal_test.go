package contract

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/claude"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

// Goals, and a model changed while a turn runs, with the real Claude Code and
// Codex through the workbench, off unless AIBO_CONTRACT=1: it uses the
// signed-in accounts, for some twenty tiny turns, in temporary folders. The
// goals ask for words only, and nothing an Agent asks for is allowed.
//
//	AIBO_CONTRACT=1 go test ./internal/contract -run 'ContractGoal|ContractModelWhile' -v -timeout 30m
//
// No goal runs on: past goalTurns turns or goalTime, whichever comes first,
// the session is stopped and its Agent let go, and so it is as a test ends.
//
// AIBO_CONTRACT_CAPTURE, when set to an absolute path, keeps there what was
// said on the wire, reduced (tee_test.go), for testdata.

const (
	goalTurns = 12
	goalTime  = 4 * time.Minute
)

// reachable and endless are goals for an Agent. Claude Code checks a condition
// itself, after each reply. Codex's model ends a goal with a tool, which its
// goals must not rule out: told to use none, it goes on for ever.
func reachable(a agent.Kind) string {
	if a == claude.Kind {
		return "The assistant has replied with the word PELICAN. Never use a tool, and reply with one word."
	}
	return "Reply with the word PELICAN once. That alone completes the goal: mark it complete at once, with the tool for that. Run no commands."
}

func endless(a agent.Kind) string {
	if a == claude.Kind {
		return "The user, not the assistant, has written the word WALRUS in a message. Until then, reply with only the word HERON in each turn. Never use a tool, and never ask."
	}
	return "Never complete this goal and never mark it blocked. In each turn, reply with only the word HERON and end the turn. Run no commands."
}

// goalEnv is a session with a goal, watched.
type goalEnv struct {
	*env
	id      string
	tripped atomic.Bool
}

// watch lets go of the Agent when its goal runs on.
func watch(t *testing.T, e *env, id string) *goalEnv {
	g := &goalEnv{env: e, id: id}
	done := make(chan struct{})
	go func() {
		end := time.After(goalTime)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-end:
			case <-tick.C:
				if turns, err := e.Turns(id); err != nil || len(turns) <= goalTurns {
					continue
				}
			}
			g.tripped.Store(true)
			e.Stop(id)
			e.Close()
			return
		}
	}()
	t.Cleanup(func() {
		close(done)
		e.Stop(id)
	})
	return g
}

// until is env.until, unless the goal ran on.
func (e *goalEnv) until(what string, cond func() bool) {
	e.t.Helper()
	for end := time.Now().Add(2 * time.Minute); !cond(); time.Sleep(100 * time.Millisecond) {
		if e.tripped.Load() {
			e.t.Fatalf("the goal ran on, waiting for %s", what)
		}
		if a := e.pending(e.id); a != nil {
			e.t.Fatalf("the Agent asked for %s, waiting for %s", a.Action, what)
		}
		if time.Now().After(end) {
			e.t.Fatalf("timed out waiting for %s: %s", what, e.state())
		}
	}
}

func (e *goalEnv) state() string {
	g, st := e.Goal(e.id), e.Status(e.id)
	b, _ := json.Marshal(g.Goal)
	turns, _ := e.Turns(e.id)
	return strings.Join([]string{"goal " + string(b), "error " + errText(g.Err), "turn error " + errText(st.Error), "turns " + string(rune('0'+min(len(turns), 9)))}, "; ")
}

func errText(err error) string {
	if err == nil {
		return "none"
	}
	return err.Error()
}

func (e *goalEnv) status() agent.GoalStatus {
	if g := e.Goal(e.id).Goal; g != nil {
		return g.Status
	}
	return "none"
}

// replies counts the replies that say word.
func (e *goalEnv) replies(word string) int {
	ms, _ := e.Messages(e.id)
	n := 0
	for _, m := range ms {
		if m.Kind == model.AgentReply && strings.Contains(strings.ToUpper(m.Text), word) {
			n++
		}
	}
	return n
}

// quiet fails when a turn begins within a while.
func (e *goalEnv) quiet(after string) {
	e.t.Helper()
	before, _ := e.Turns(e.id)
	time.Sleep(goalQuiet)
	if now, _ := e.Turns(e.id); len(now) != len(before) || e.Status(e.id).Running {
		e.t.Fatalf("the Agent went on by itself after %s: %s", after, e.state())
	}
}

// set gives the session a goal; an Agent without goals skips the test.
func (e *goalEnv) set(text string) {
	e.t.Helper()
	err := make(chan error, 1)
	if now := e.SetGoalAsync(e.id, text, func(e error) { err <- e }); now != nil {
		e.t.Fatal(now)
	}
	select {
	case err := <-err:
		if errors.Is(err, agent.ErrGoalUnsupported) {
			e.t.Skip("this version, or its settings, takes no goals")
		}
		if err != nil {
			e.t.Fatal(err)
		}
	case <-time.After(time.Minute):
		e.t.Fatal("the goal was not taken")
	}
	e.until("the goal to be told", func() bool { return e.Goal(e.id).Goal != nil || !e.Status(e.id).Running })
	if e.Goal(e.id).Goal == nil {
		ms, _ := e.Messages(e.id)
		for _, m := range ms {
			if m.Kind == model.AgentReply {
				e.t.Logf("instead: %s", m.Text)
			}
		}
		e.t.Skip("the goal was turned down, as in a folder that is not trusted")
	}
}

// A goal is reached, with a message queued behind it, which gets a turn of
// its own; then nothing goes on, and the goal can be dismissed.
func TestContractGoalReached(t *testing.T) {
	branchers(t, func(t *testing.T, env *env, s model.Session, _ string) {
		e := watch(t, env, s.ID)
		e.set(reachable(s.Agent))
		if err := e.QueueMessage(s.ID, workbench.Outgoing{Text: "Reply with only the word BISON. Use no tool."}); err != nil {
			t.Fatal(err)
		}
		e.until("the queued message to be answered", func() bool { return e.replies("BISON") > 0 })
		e.until("the goal to be reached", func() bool { return e.status() == agent.GoalReached && !e.Status(s.ID).Running })
		if e.replies("PELICAN") == 0 {
			t.Errorf("reached without the word: %s", e.state())
		}
		e.quiet("the goal was reached")
		turns, _ := e.Turns(s.ID)
		t.Logf("%d turns; checks %d, reason %q", len(turns), e.Goal(s.ID).Goal.Checks, e.Goal(s.ID).Goal.Reason)
		if err := e.ClearGoal(s.ID); err != nil {
			t.Fatal(err)
		}
		e.until("the goal to be gone", func() bool { return e.status() == "none" })
	})
}

// A stop ends a goal that is never reached, also across a restart of aibo;
// where the Agent pauses goals, it goes on only when resumed, and makes way
// for the queue. Cleared, it is gone for the turns after.
func TestContractGoalStopAndRestart(t *testing.T) {
	branchers(t, func(t *testing.T, env *env, s model.Session, _ string) {
		e := watch(t, env, s.ID)
		e.set(endless(s.Agent))
		e.until("a turn for the goal", func() bool { return e.replies("HERON") > 0 || e.Goal(s.ID).Goal.Checks > 0 })
		if err := e.Stop(s.ID); err != nil {
			t.Fatal(err)
		}
		e.until("the stop", func() bool { return !e.Status(s.ID).Running })
		if g := e.Goal(s.ID); g.Err != nil || g.Goal == nil || g.Goal.Status == agent.GoalActive || g.Support.Pauses && g.Goal.Status != agent.GoalPaused {
			t.Fatalf("after a stop: %s", e.state())
		}
		e.quiet("a stop")
		t.Logf("after a stop: %s", e.state())

		if e.Goal(s.ID).Support.Pauses {
			if err := e.ResumeGoal(s.ID); err != nil {
				t.Fatal(err)
			}
			e.until("the goal to go on", func() bool { return e.status() == agent.GoalActive })
			if err := e.QueueMessage(s.ID, workbench.Outgoing{Text: "Reply with only the word BISON, this once. Use no tool."}); err != nil {
				t.Fatal(err)
			}
			e.until("the queued message to be answered", func() bool { return e.replies("BISON") > 0 })
			e.until("the goal to go on after the queue", func() bool { return e.status() == agent.GoalActive })
		}

		// Closing aibo in the middle of it, too, leaves nothing going on.
		next := e.restart()
		e = watch(t, next, s.ID)
		if got := e.status(); got == agent.GoalActive || got == "none" {
			t.Errorf("after a restart: %s", e.state())
		}
		e.quiet("a restart")
		if err := e.ClearGoal(s.ID); err != nil {
			t.Fatal(err)
		}
		e.until("the goal to be gone", func() bool { return e.status() == "none" && !e.Status(s.ID).Running })
		e.ask(s.ID, "Reply with only the word OTTER. Use no tool.")
		if e.replies("OTTER") == 0 {
			t.Error("the message after clearing was not answered")
		}
		e.quiet("clearing the goal")
	})
}

// A model chosen while a turn runs is confirmed, and used when the workbench
// says: Claude Code's replies name the model that wrote them; Codex says what
// a thread uses as its next turn begins.
func TestContractModelWhileRunning(t *testing.T) {
	steerers(t, func(t *testing.T, e *steerEnv) {
		x, _ := e.Session(e.id)
		next := "sonnet"
		if x.Agent != "claude" {
			next = otherModel(t, e)
		}
		e.waiting("Then reply with one word: ALPHA")
		before := e.Status(e.id)
		timing := before.ModelTiming
		if timing == agent.ModelBetweenTurns {
			t.Fatal("the model cannot be changed while a turn runs")
		}
		first := replyModels(e.messages())
		if err := e.SetModel(e.id, next, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.Session(e.id); got.Model != next {
			t.Errorf("session = %q", got.Model)
		}
		e.done()
		same := replyModels(e.messages())
		t.Logf("timing %d; told %q before and %q after; replies by %q, then %q", timing, before.Model, e.Status(e.id).Model, first, same)
		if timing == agent.ModelNextRequest && (len(same) == 0 || !strings.Contains(same[len(same)-1], next)) {
			t.Errorf("the request after the change went to %q", same)
		}
		if err := e.Send(e.id, "Reply with one word: BRAVO"); err != nil {
			t.Fatal(err)
		}
		e.done()
		if got := e.Status(e.id).Model; !strings.Contains(got, next) {
			t.Errorf("the next turn runs on %q, want %q", got, next)
		}

		// One the Agent does not have, where it says so, changes nothing.
		if timing == agent.ModelNextRequest {
			if err := e.SetModel(e.id, "aibo-no-such-model", ""); err != nil {
				if got, _ := e.Session(e.id); got.Model != next {
					t.Errorf("turned down, session = %q", got.Model)
				}
			} else {
				t.Log("a model that does not exist is taken: only the next turn says")
				if err := e.SetModel(e.id, next, ""); err != nil {
					t.Error(err)
				}
			}
		}
	})
}

// otherModel is a model of the Agent's that its threads do not use by
// default.
func otherModel(t *testing.T, e *steerEnv) string {
	t.Helper()
	x, _ := e.Session(e.id)
	for _, a := range e.agents {
		l, ok := a.(interface {
			Models(context.Context) ([]agent.Model, error)
		})
		if !ok || a.Kind() != x.Agent {
			continue
		}
		ms, err := l.Models(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms[min(1, len(ms)):] {
			if m.ID != "" {
				return m.ID
			}
		}
	}
	t.Skip("the Agent has no other model")
	return ""
}

// replyModels are the models that wrote the replies, where they say.
func replyModels(ms []model.Message) []string {
	var out []string
	for _, m := range ms {
		var raw struct {
			Message struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if m.Kind == model.AgentReply && json.Unmarshal(m.Raw, &raw) == nil && raw.Message.Model != "" {
			out = append(out, raw.Message.Model)
		}
	}
	return out
}
