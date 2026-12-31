package fake

import (
	"context"
	"strconv"

	"github.com/chldu2000/aibo/internal/agent"
)

// RevertWith makes the fake's native sessions go back in place
// (agent.Reverter) as fn answers; nil, as at first, makes them unable to.
func (a *Agent) RevertWith(fn func(agent.RevertPoint) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revert = fn
}

func (a *Agent) RevertsInPlace() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revert != nil
}

func (s *session) Revert(_ context.Context, p agent.RevertPoint) error {
	s.agent.mu.Lock()
	fn := s.agent.revert
	s.agent.mu.Unlock()
	return fn(p)
}

// Rewind answers what going back to a checkpoint of the files changes. Dry,
// it only tells.
type Rewind func(checkpoint string, dry bool) (agent.FileRewind, error)

// RewindWith makes each turn sent name a checkpoint of the files, "cp-1",
// "cp-2"..., and fn answer going back to one. nil, as at first, keeps no
// checkpoints.
func (a *Agent) RewindWith(fn Rewind) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rewind = fn
}

func (s *session) PreviewFiles(_ context.Context, checkpoint string) (agent.FileRewind, error) {
	return s.rewind(checkpoint, true)
}

func (s *session) RewindFiles(_ context.Context, checkpoint string) (agent.FileRewind, error) {
	return s.rewind(checkpoint, false)
}

func (s *session) rewind(checkpoint string, dry bool) (agent.FileRewind, error) {
	s.agent.mu.Lock()
	fn := s.agent.rewind
	s.agent.mu.Unlock()
	if fn == nil {
		return agent.FileRewind{}, agent.Undelivered(agent.ErrNoCheckpoint)
	}
	return fn(checkpoint, dry)
}

// checkpoint names the next turn's checkpoint, "" when none is kept. a.mu is
// held.
func (a *Agent) checkpoint() string {
	if a.rewind == nil {
		return ""
	}
	a.checkpoints++
	return "cp-" + strconv.Itoa(a.checkpoints)
}
