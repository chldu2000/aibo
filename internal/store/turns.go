package store

import (
	"database/sql"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// BeginTurn records that a turn began, or that one that ended goes on.
func (s *Store) BeginTurn(sessionID string, t model.Turn) error {
	return beginTurn(s.db, sessionID, t)
}

// execer is the database, or a transaction of it.
type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

func beginTurn(db execer, sessionID string, t model.Turn) error {
	_, err := db.Exec(`INSERT INTO turns (id, session_id, started_at) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET started_at = excluded.started_at, native_id = '', ended_at = NULL, reason = '', native_reason = '', native_session = '', boundary = ''`,
		t.ID, sessionID, ms(t.StartedAt))
	return err
}

// BeginTurnWith records a turn with the user message that begins it
// (AppendMessage), both or neither.
func (s *Store) BeginTurnWith(sessionID string, t model.Turn, m model.Message) (int, error) {
	return s.BeginQueuedTurn(sessionID, t, m, "")
}

// BeginQueuedTurn is BeginTurnWith for the message queuedID of the queue,
// which leaves the queue in the same transaction; "" for one sent at once.
func (s *Store) BeginQueuedTurn(sessionID string, t model.Turn, m model.Message, queuedID string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	seq, err := appendMessage(tx, sessionID, m)
	if err != nil {
		return 0, err
	}
	if err := beginTurn(tx, sessionID, t); err != nil {
		return 0, err
	}
	if queuedID != "" {
		if err := changeOne(tx, `DELETE FROM queue WHERE id = ? AND session_id = ?`, queuedID, sessionID); err != nil {
			return 0, err
		}
	}
	return seq, tx.Commit()
}

// AdoptTurn gives the messages from fromSeq on that name no turn, those of
// a turn from before turns were kept, the turn t, which goes on.
func (s *Store) AdoptTurn(sessionID string, t model.Turn, fromSeq int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := beginTurn(tx, sessionID, t); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE messages SET turn_id = ? WHERE session_id = ? AND seq >= ? AND turn_id = ''`, t.ID, sessionID, fromSeq); err != nil {
		return err
	}
	return tx.Commit()
}

// EndTurn records how a turn ended.
func (s *Store) EndTurn(t model.Turn) error {
	return endTurn(s.db, t)
}

func endTurn(db execer, t model.Turn) error {
	_, err := db.Exec(`UPDATE turns SET ended_at = ?, reason = ?, native_reason = ?, native_session = ?, boundary = ? WHERE id = ?`,
		ms(t.EndedAt), string(t.Reason), t.Native, t.NativeSession, t.Boundary, t.ID)
	return err
}

// SetTurnNativeID records the Agent's own ID of a turn.
func (s *Store) SetTurnNativeID(id, nativeID string) error {
	_, err := s.db.Exec(`UPDATE turns SET native_id = ? WHERE id = ?`, nativeID, id)
	return err
}

// Turns returns a session's turns in the order they first began.
func (s *Store) Turns(sessionID string) ([]model.Turn, error) {
	rows, err := s.db.Query(`SELECT id, native_id, started_at, ended_at, reason, native_reason, native_session, boundary, checkpoint, checkpoint_session FROM turns WHERE session_id = ? ORDER BY rowid`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Turn
	for rows.Next() {
		var t model.Turn
		var reason string
		var started, ended sql.NullInt64
		if err := rows.Scan(&t.ID, &t.NativeID, &started, &ended, &reason, &t.Native, &t.NativeSession, &t.Boundary, &t.Checkpoint, &t.CheckpointSession); err != nil {
			return nil, err
		}
		t.StartedAt, t.EndedAt, t.Reason = fromMS(started), fromMS(ended), agent.EndReason(reason)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetDelivery records how far a user message got. It is apart from
// UpdateMessage, as the message itself ended when it was recorded.
func (s *Store) SetDelivery(sessionID string, m model.Message) error {
	_, err := s.db.Exec(`UPDATE messages SET delivery = ?, delivery_by = ? WHERE session_id = ? AND seq = ?`,
		string(m.Delivery), string(m.DeliveryBy), sessionID, m.Seq)
	return err
}

// EndLostTurns ends the turns a run left without finishing them, at t, for
// a reason unknown. Whether the Agent got their messages is unknown too,
// unless it had confirmed them.
func (s *Store) EndLostTurns(t time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE messages SET delivery = ? WHERE delivery IN (?, ?)
		AND (session_id, turn_id) IN (SELECT session_id, id FROM turns WHERE ended_at IS NULL)`,
		string(model.DeliveryUnknown), string(model.Submitting), string(model.Submitted)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE turns SET ended_at = ?, reason = ? WHERE ended_at IS NULL`, ms(t), string(agent.EndUnknown)); err != nil {
		return err
	}
	return tx.Commit()
}

// AddMarker adds a marker to a session.
func (s *Store) AddMarker(sessionID string, m model.Marker) error {
	return addMarker(s.db, sessionID, m)
}

func addMarker(db execer, sessionID string, m model.Marker) error {
	_, err := db.Exec(`INSERT INTO markers (session_id, after_seq, kind, trigger, pre_tokens, post_tokens, took_ms, stopped, at, from_seq, files, skipped) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, m.AfterSeq, string(m.Kind), m.Trigger, m.PreTokens, m.PostTokens, m.Took.Milliseconds(), m.Stopped, ms(m.At), m.From, m.Files, m.Skipped)
	return err
}

// Markers returns a session's markers in order.
func (s *Store) Markers(sessionID string) ([]model.Marker, error) {
	rows, err := s.db.Query(`SELECT after_seq, kind, trigger, pre_tokens, post_tokens, took_ms, stopped, at, from_seq, files, skipped FROM markers WHERE session_id = ? ORDER BY after_seq, rowid`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Marker
	for rows.Next() {
		var m model.Marker
		var kind string
		var took int64
		var at sql.NullInt64
		if err := rows.Scan(&m.AfterSeq, &kind, &m.Trigger, &m.PreTokens, &m.PostTokens, &took, &m.Stopped, &at, &m.From, &m.Files, &m.Skipped); err != nil {
			return nil, err
		}
		m.Kind, m.Took, m.At = model.MarkerKind(kind), time.Duration(took)*time.Millisecond, fromMS(at)
		out = append(out, m)
	}
	return out, rows.Err()
}
