package workbench

import (
	"context"
	"errors"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// What the user does with a session's goal. Each operation checks, then
// returns the rest, which may start the native session and waits for the
// Agent. Why that failed is kept as well (GoalState.Err), for those who did
// not wait.

// SetGoal gives the session a goal, starting or resuming its native session
// first if none runs: the Agent then begins to work at it by itself. Where a
// goal is a turn (agent.GoalSupport), it is sent as a message is.
func (w *Workbench) SetGoal(id, text string) error { return finish(w.acceptGoal(id, text)) }

// SetGoalAsync is SetGoal without waiting: only when it returns nil, done, if
// not nil, is called from another goroutine with what SetGoal would have
// returned. So are the others named so.
func (w *Workbench) SetGoalAsync(id, text string, done func(error)) error {
	rest, err := w.acceptGoal(id, text)
	return finishLater(rest, err, done)
}

// ResumeGoal has the Agent go on with a goal that rests
// (agent.ErrGoalUnsupported where it does not pause goals).
func (w *Workbench) ResumeGoal(id string) error { return finish(w.acceptResume(id)) }

func (w *Workbench) ResumeGoalAsync(id string, done func(error)) error {
	rest, err := w.acceptResume(id)
	return finishLater(rest, err, done)
}

// PauseGoal has the Agent begin no further turn for the goal. The one running
// goes on (Stop).
func (w *Workbench) PauseGoal(id string) error { return finish(w.acceptPause(id)) }

func (w *Workbench) PauseGoalAsync(id string, done func(error)) error {
	rest, err := w.acceptPause(id)
	return finishLater(rest, err, done)
}

// ClearGoal drops the goal, or dismisses one reached. An Agent that does not
// pause goals drops one in a turn, so that none may run (ErrTurnRunning).
func (w *Workbench) ClearGoal(id string) error { return finish(w.acceptClear(id)) }

func (w *Workbench) ClearGoalAsync(id string, done func(error)) error {
	rest, err := w.acceptClear(id)
	return finishLater(rest, err, done)
}

func finish(rest func() error, err error) error {
	if err != nil || rest == nil {
		return err
	}
	return rest()
}

func finishLater(rest func() error, err error, done func(error)) error {
	if err != nil {
		return err
	}
	if rest == nil {
		rest = func() error { return nil }
	}
	inBackground(rest, done)
	return nil
}

// acceptGoalCommand is the command handled ByGoal, with what followed it: a
// goal to set, or the word that drops it.
func (w *Workbench) acceptGoalCommand(id, arg string) (func() error, error) {
	switch {
	case arg == "":
		return nil, &PickError{Control: agent.ByGoal}
	case strings.EqualFold(arg, agent.GoalClear):
		return w.acceptClear(id)
	}
	return w.acceptGoal(id, arg)
}

// goalSession returns a session whose goal can be changed now. w.mu is held.
func (w *Workbench) goalSession(id string) (*session, error) {
	s := w.sessions[id]
	switch {
	case s == nil:
		return nil, ErrNoSuchSession
	case w.closing:
		return nil, errWorkbenchClosing
	case s.info.ReadOnly || s.info.Temporary:
		return nil, ErrReadOnlySession
	case s.resumeFailed != nil:
		return nil, ErrNeedsRecovery
	case s.goal.changing:
		return nil, ErrTurnRunning
	case !w.goalSupport(s).Goals:
		return nil, agent.ErrGoalUnsupported
	}
	return s, nil
}

// changeGoal marks the goal as changing, and returns the rest: connecting,
// then do, unless the user stopped it before and do is to set it going. w.mu
// is held, and released.
func (w *Workbench) changeGoal(id string, s *session, to agent.GoalStatus, do func(context.Context, agent.Session, agent.GoalSupport) error) func() error {
	s.goal.changing, s.goal.err = true, nil
	w.mu.Unlock()
	w.notify(Change{SessionID: id})
	return func() error {
		// What stops a message stops it too.
		err := w.prestart(id)
		w.mu.Lock()
		native, support := s.native, s.goal.support
		stopped := s.goal.stopped && to == agent.GoalActive
		s.goal.asked = s.goal.told
		w.mu.Unlock()
		switch {
		case err != nil:
		case native == nil:
			err = agent.ErrClosed
		case stopped:
			err = ErrGoalStopped
		case !support.Goals:
			err = agent.ErrGoalUnsupported
		default:
			ctx, cancel := context.WithTimeout(context.Background(), goalTimeout)
			defer cancel()
			err = do(ctx, native, support)
		}
		return w.goalDone(id, s, native, to, err)
	}
}

// startsGoal says why no goal can be set going now, or nil. w.mu is held.
func (s *session) startsGoal() error {
	switch {
	case s.busy():
		return ErrTurnRunning
	case s.queueWaits():
		return ErrQueueWaiting
	}
	return nil
}

func (w *Workbench) acceptGoal(id, text string) (func() error, error) {
	text = strings.TrimSpace(text)
	w.mu.Lock()
	s, err := w.goalSession(id)
	switch {
	case err != nil:
	case text == "":
		err = ErrEmptyMessage
	case s.info.Goal.Open():
		err = ErrGoalExists
	default:
		err = s.startsGoal()
	}
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	s.goal.stopped, s.goal.held, s.halt = false, false, NotPaused
	asTurn := false
	rest := w.changeGoal(id, s, agent.GoalActive, func(ctx context.Context, native agent.Session, support agent.GoalSupport) error {
		keeper, ok := native.(agent.GoalKeeper)
		if asTurn = !support.Pauses || !ok; asTurn {
			return nil
		}
		if err := keeper.SetGoal(ctx, text); err != nil {
			return err
		}
		w.titleFromGoal(id, s, text)
		return nil
	})
	return func() error {
		if err := rest(); err != nil || !asTurn {
			return err
		}
		return w.sendGoal(id, text)
	}, nil
}

// titleFromGoal names a session begun with a goal, which no message will.
func (w *Workbench) titleFromGoal(id string, s *session, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s.info.Title == "" && !s.info.TitleManual {
		s.info.Title = defaultTitle(text)
		w.st.SetTitle(id, s.info.Title, false)
	}
}

// sendGoal sends the Agent's command for goals, as a turn.
func (w *Workbench) sendGoal(id, text string) error {
	w.mu.Lock()
	s := w.sessions[id]
	if s == nil {
		w.mu.Unlock()
		return ErrNoSuchSession
	}
	if s.goal.stopped && text != agent.GoalClear {
		w.mu.Unlock()
		return ErrGoalStopped
	}
	name := string(agent.ByGoal)
	cmds, _ := w.knownCommands(s)
	for _, c := range cmds {
		if c.Handling == agent.ByGoal {
			name = c.Name
		}
	}
	w.mu.Unlock()
	rest, err := w.accept(id, Outgoing{Command: name, Text: text, goal: true}, "", nil)
	if err != nil {
		return err
	}
	w.notify(Change{SessionID: id})
	return rest()
}

func (w *Workbench) acceptResume(id string) (func() error, error) {
	w.mu.Lock()
	s, err := w.goalSession(id)
	switch {
	case err != nil:
	case !s.info.Goal.Open():
		err = ErrNoGoal
	case !w.goalSupport(s).Pauses:
		err = agent.ErrGoalUnsupported
	default:
		err = s.startsGoal()
	}
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	s.goal.stopped, s.goal.held, s.halt = false, false, NotPaused
	return w.changeGoal(id, s, agent.GoalActive, func(ctx context.Context, native agent.Session, _ agent.GoalSupport) error {
		keeper, ok := native.(agent.GoalKeeper)
		if !ok {
			return agent.ErrGoalUnsupported
		}
		return keeper.ResumeGoal(ctx)
	}), nil
}

func (w *Workbench) acceptPause(id string) (func() error, error) {
	w.mu.Lock()
	s, err := w.goalSession(id)
	switch {
	case err != nil:
	case s.goal.held:
		// Paused already: now it does not go on after the queue either.
		s.goal.held = false
		w.mu.Unlock()
		w.notify(Change{SessionID: id})
		return nil, nil
	case !s.info.Goal.Open():
		err = ErrNoGoal
	case !s.goalGoing():
		err = agent.ErrGoalUnsupported
	}
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	return w.changeGoal(id, s, agent.GoalPaused, func(ctx context.Context, native agent.Session, _ agent.GoalSupport) error {
		keeper, ok := native.(agent.GoalKeeper)
		if !ok {
			return agent.ErrGoalUnsupported
		}
		return keeper.PauseGoal(ctx)
	}), nil
}

func (w *Workbench) acceptClear(id string) (func() error, error) {
	w.mu.Lock()
	s, err := w.goalSession(id)
	if errors.Is(err, agent.ErrGoalUnsupported) {
		s, err = w.sessions[id], nil
	}
	switch {
	case err != nil:
		w.mu.Unlock()
		return nil, err
	case s.info.Goal == nil:
		w.mu.Unlock()
		return nil, nil
	case !w.goalSupport(s).Goals, !s.info.Goal.Open() && !s.goal.support.Pauses:
		// Only its words are left, here: it is reached, or the Agent, by now
		// another version, has no goals. One the Agent tells again as it
		// connects is not taken up (goalChanged).
		w.keepGoal(id, s, nil)
		s.goal.err = nil
		w.mu.Unlock()
		w.notify(Change{SessionID: id})
		return nil, nil
	case s.busy() && !s.goal.support.Pauses:
		w.mu.Unlock()
		return nil, ErrTurnRunning
	}
	s.goal.held = false
	asTurn := false
	rest := w.changeGoal(id, s, goalCleared, func(ctx context.Context, native agent.Session, support agent.GoalSupport) error {
		keeper, ok := native.(agent.GoalKeeper)
		if asTurn = !support.Pauses || !ok; asTurn {
			return nil
		}
		return keeper.ClearGoal(ctx)
	})
	return func() error {
		if err := rest(); err != nil || !asTurn {
			return err
		}
		return w.sendGoal(id, agent.GoalClear)
	}, nil
}
