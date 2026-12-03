package workbench

import (
	"context"
	"errors"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
)

var (
	ErrQuestionUnsupported = errors.New("the agent does not support answering questions")
	ErrQuestionIncomplete  = errors.New("answers are missing for one or more questions")
)

// RespondQuestion sends answers for a pending question request.
func (w *Workbench) RespondQuestion(sessionID, approvalID string, answers map[string][]string) error {
	w.mu.Lock()
	s, a, err := w.pendingApproval(sessionID, approvalID)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	if a.Action != agent.ActionQuestion {
		w.mu.Unlock()
		return ErrNoSuchApproval
	}
	native, ok := s.native.(agent.QuestionAnswerer)
	if !ok {
		w.mu.Unlock()
		return ErrQuestionUnsupported
	}
	if len(a.Questions) == 0 {
		w.mu.Unlock()
		return ErrQuestionIncomplete
	}
	recorded := make(map[string][]string, len(a.Questions))
	for _, q := range a.Questions {
		values := answers[q.Key]
		if len(values) == 0 {
			w.mu.Unlock()
			return ErrQuestionIncomplete
		}
		recorded[q.Key] = slices.Clone(values)
	}
	a.QuestionAnswers = recorded
	changed := w.recordApproval(sessionID, s, a)
	w.mu.Unlock()
	w.notify(Change{SessionID: sessionID, Message: changed})
	if err := native.RespondQuestion(context.Background(), approvalID, recorded); err != nil {
		w.mu.Lock()
		a.QuestionAnswers = nil
		changed = w.recordApproval(sessionID, s, a)
		w.mu.Unlock()
		w.notify(Change{SessionID: sessionID, Message: changed})
		return err
	}
	return nil
}
