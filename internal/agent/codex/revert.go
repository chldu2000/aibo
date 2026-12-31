package codex

import (
	"context"
	"errors"
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
)

// Going back in a thread: thread/revert drops the turn named and those after
// it from the context. It leaves files as they are.
//
// Codex does it only for some threads (its error speaks of a paginated
// history), and its answer is not documented: nothing counts as done until
// the turns the thread is left with say so. TestContractRevert checks it.

// RevertsInPlace: with thread/revert.
func (a *Agent) RevertsInPlace() bool { return true }

var errNotReverted = errors.New("the thread does not end at the turn asked for")

func (s *session) Revert(ctx context.Context, p agent.RevertPoint) error {
	s.mu.Lock()
	id, running, closed := s.id, s.running, s.closed || s.closing
	s.mu.Unlock()
	switch {
	case closed:
		return agent.Undelivered(agent.ErrClosed)
	case running:
		return agent.ErrBusy
	}
	var res struct {
		Thread struct {
			Turns turnIDs `json:"turns"`
		} `json:"thread"`
	}
	failed := s.srv.call(ctx, "thread/revert", map[string]any{"threadId": id, "beforeTurnId": p.Before}, &res)
	if agent.IsUndelivered(failed) {
		return failed
	}
	if failed != nil || len(res.Thread.Turns) == 0 {
		if err := s.srv.call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true}, &res); err != nil {
			// As text: that the read was turned down says nothing of the
			// revert, which may have been done.
			return fmt.Errorf("thread/revert: %w; thread/read: %v", errors.Join(errNotReverted, failed), err)
		}
	}
	turns := res.Thread.Turns
	if n := len(turns); n > 0 && turns[n-1].ID == p.Keep {
		return nil
	}
	err := fmt.Errorf("thread/revert: %w", errors.Join(errNotReverted, failed))
	for _, t := range turns {
		if t.ID == p.Before {
			return agent.Undelivered(err) // it is still there
		}
	}
	return err
}
