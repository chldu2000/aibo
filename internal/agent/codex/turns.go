package codex

import (
	"context"
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
)

// InputSupport: turn/start, review/start and thread/start ("/clear") are
// answered once Codex has the input. turn/steer takes text, which the files
// mentioned are too; its schema has images as well, left out until
// TestContractSteer covers them.
func (s *session) InputSupport() map[agent.InputKind]agent.InputSupport {
	acked := agent.InputSupport{Acknowledged: true}
	steers := agent.InputSupport{Acknowledged: true, WhileRunning: true, Steer: true}
	return map[agent.InputKind]agent.InputSupport{
		agent.InputText: steers, agent.InputFile: steers, agent.InputImage: acked, agent.InputCommand: acked,
	}
}

// Steer adds input to the running turn (turn/steer), which Codex refuses
// when another turn, or none, runs by then: expectedTurnId. Its answer
// confirms the input, and so does the user message Codex adds to the turn,
// named by the ID given here, should the answer be lost (thread.completed).
func (s *session) Steer(ctx context.Context, turn agent.Turn) error {
	s.mu.Lock()
	if s.closed || s.closing {
		s.mu.Unlock()
		return agent.Undelivered(agent.ErrClosed)
	}
	target := s.turn
	if !s.running || target == "" || !s.steerable || s.interrupting {
		s.mu.Unlock()
		return agent.Undelivered(agent.ErrNoTurnToSteer)
	}
	params := map[string]any{"threadId": s.id, "expectedTurnId": target, "clientUserMessageId": turn.ID,
		"input": turnInput(withFiles(turn.Text, turn.Files), turn.Images)}
	s.mu.Unlock()
	var res struct {
		TurnID string `json:"turnId"`
	}
	if err := s.srv.call(ctx, "turn/steer", params, &res); err != nil {
		return err
	}
	if res.TurnID != target {
		return fmt.Errorf("turn/steer answered with turn %q, not %q", res.TurnID, target)
	}
	s.emit(agent.Delivered{TurnID: turn.ID, NativeID: res.TurnID, By: agent.ByResponse})
	return nil
}
