package workbench

import (
	"context"
	"errors"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
)

var (
	ErrQuestionUnsupported = errors.New("the agent does not support answering questions")
	ErrQuestionIncomplete  = errors.New("one or more question answers are missing or invalid")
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
	if _, err := agent.QuestionContent(a.Questions, answers); err != nil {
		w.mu.Unlock()
		return ErrQuestionIncomplete
	}
	submitted := make(map[string][]string, len(a.Questions))
	recorded := make(map[string][]string, len(a.Questions))
	copyAnswer := func(q agent.Question) {
		if values, ok := answers[q.Key]; ok {
			submitted[q.Key] = slices.Clone(values)
			if !q.Secret {
				recorded[q.Key] = slices.Clone(values)
			}
		}
	}
	for _, q := range a.Questions {
		copyAnswer(q)
		if q.Custom != nil {
			copyAnswer(*q.Custom)
		}
	}
	a.QuestionAnswered, a.QuestionAnswers = true, recorded
	changed := w.recordApproval(sessionID, s, a)
	w.mu.Unlock()
	w.notify(Change{SessionID: sessionID, Message: changed})
	if err := native.RespondQuestion(context.Background(), approvalID, submitted); err != nil {
		w.mu.Lock()
		a.QuestionAnswered, a.QuestionAnswers = false, nil
		changed = w.recordApproval(sessionID, s, a)
		w.mu.Unlock()
		w.notify(Change{SessionID: sessionID, Message: changed})
		return err
	}
	return nil
}
