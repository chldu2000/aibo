package store

import (
	"errors"

	"github.com/chldu2000/aibo/internal/model"
)

// FinishBackgroundTool accepts one late result for a tool that was still
// pending when its turn ended. Check its identity and state in the write
// itself so neither a stale event nor a duplicate can overwrite a result.
func (s *Store) FinishBackgroundTool(sessionID string, m model.Message) error {
	t := m.Tool
	if m.Kind != model.ToolCall || m.State != model.Done || t == nil || !t.Done ||
		t.NativeThread == "" || t.NativeItem == "" {
		return ErrMessageEnded
	}
	detail := detailOf(m)
	if detail == nil {
		return errors.New("store: cannot encode background tool result")
	}
	res, err := s.db.Exec(`UPDATE messages SET state = ?, raw = ?, finished_at = ?, detail = ?
		WHERE session_id = ? AND seq = ? AND kind = ? AND state = ?
		AND json_extract(detail, '$.tool.NativeThread') = ?
		AND json_extract(detail, '$.tool.NativeItem') = ?
		AND json_extract(detail, '$.tool.Done') = 0`,
		string(model.Done), rawValue(m.Raw), finished(m), detail, sessionID, m.Seq,
		string(model.ToolCall), string(model.Interrupted), t.NativeThread, t.NativeItem)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrMessageEnded
	}
	return nil
}
