package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
)

// Going back to earlier files: Claude Code keeps the files its own editing
// tools change, at each user message, and puts them back when asked with
// that message's uuid (rewind_files). What commands change it does not keep.
//
// Written after the Agent SDK's rewindFiles; TestContractRewindFiles checks
// it against the installed Claude Code.

// checkpointEnv has Claude Code keep the files under stream-json too.
const checkpointEnv = "CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true"

func (s *session) PreviewFiles(ctx context.Context, checkpoint string) (agent.FileRewind, error) {
	return s.rewind(ctx, checkpoint, true)
}

func (s *session) RewindFiles(ctx context.Context, checkpoint string) (agent.FileRewind, error) {
	return s.rewind(ctx, checkpoint, false)
}

func (s *session) rewind(ctx context.Context, checkpoint string, dry bool) (agent.FileRewind, error) {
	if s.readOnly {
		return agent.FileRewind{}, agent.Undelivered(errReadOnly)
	}
	raw, err := s.query(ctx, "rewind", map[string]any{"subtype": "rewind_files", "user_message_id": checkpoint, "dry_run": dry})
	if err != nil {
		return agent.FileRewind{}, err
	}
	return rewound(raw)
}

// rewound reads the answer to rewind_files.
func rewound(raw json.RawMessage) (agent.FileRewind, error) {
	var r struct {
		Subtype  string `json:"subtype"`
		Error    string `json:"error"`
		Response *struct {
			CanRewind    *bool    `json:"canRewind"`
			Error        string   `json:"error"`
			FilesChanged []string `json:"filesChanged"`
			Insertions   int      `json:"insertions"`
			Deletions    int      `json:"deletions"`
			// Files it could not keep, and so leaves as they are.
			SkippedLinks int `json:"skippedLinks"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return agent.FileRewind{}, fmt.Errorf("rewind_files: %w", err)
	}
	a := r.Response
	switch {
	case r.Subtype == "error":
		return agent.FileRewind{}, fmt.Errorf("rewind_files: %s", r.Error)
	case a == nil || a.CanRewind == nil:
		return agent.FileRewind{}, errors.New("rewind_files: Claude Code did not say whether it can")
	case !*a.CanRewind:
		return agent.FileRewind{}, agent.Undelivered(fmt.Errorf("%w: %s", agent.ErrNoCheckpoint, a.Error))
	}
	return agent.FileRewind{Files: a.FilesChanged, Insertions: a.Insertions, Deletions: a.Deletions, Skipped: a.SkippedLinks}, nil
}

// query sends a control request between turns and waits for its answer. An
// error that is not undelivered leaves unknown whether it was carried out.
func (s *session) query(ctx context.Context, prefix string, request map[string]any) (json.RawMessage, error) {
	return s.asked(ctx, prefix, request, false)
}

// asked is query, with during also while a turn runs.
func (s *session) asked(ctx context.Context, prefix string, request map[string]any, during bool) (json.RawMessage, error) {
	s.mu.Lock()
	switch {
	case s.closing:
		s.mu.Unlock()
		return nil, agent.Undelivered(agent.ErrClosed)
	case s.running && !during:
		s.mu.Unlock()
		return nil, agent.ErrBusy
	}
	s.nextReq++
	id := fmt.Sprintf("%s-%d", prefix, s.nextReq)
	ch := make(chan json.RawMessage, 1)
	s.parser.answers[id] = ch
	err := s.write(map[string]any{"type": "control_request", "request_id": id, "request": request})
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.parser.answers, id)
		s.mu.Unlock()
	}()
	if err != nil {
		return nil, err
	}
	select {
	case raw := <-ch:
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.exited:
	}
	select {
	case raw := <-ch: // its last word
		return raw, nil
	default:
		return nil, agent.ErrClosed
	}
}

// answered gives the answer to a control request to the query waiting for
// it, if one does. The session's mu is held.
func (p *parser) answered(request string, response json.RawMessage) bool {
	ch, ok := p.answers[request]
	if ok {
		delete(p.answers, request)
		ch <- response
	}
	return ok
}
