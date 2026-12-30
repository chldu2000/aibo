package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/chldu2000/aibo/internal/model"
)

// The sessions' queues: messages waiting to be sent, in order. A row is
// there until its message is recorded, in the same transaction
// (BeginQueuedTurn), so that it is never in both places, nor in neither.

// queuedDetail is what the queue's detail column holds.
type queuedDetail struct {
	Mentions    []model.Mention    `json:"mentions,omitempty"`
	Attachments []model.Attachment `json:"attachments,omitempty"`
	Refs        []string           `json:"refs,omitempty"`
}

func queuedDetailOf(q model.Queued) (string, error) {
	b, err := json.Marshal(queuedDetail{q.Mentions, q.Attachments, q.Refs})
	return string(b), err
}

// AddQueued puts a message at the end of a session's queue.
func (s *Store) AddQueued(sessionID string, q model.Queued) error {
	d, err := queuedDetailOf(q)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO queue (id, session_id, position, version, text, detail, created_at, state)
		VALUES (?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM queue WHERE session_id = ?), ?, ?, ?, ?, ?)`,
		q.ID, sessionID, sessionID, q.Version, q.Text, d, ms(q.CreatedAt), string(q.State))
	return err
}

// Queues returns every session's queue, in order, by session.
func (s *Store) Queues() (map[string][]model.Queued, error) {
	rows, err := s.db.Query(`SELECT session_id, id, version, text, detail, created_at, state FROM queue ORDER BY session_id, position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]model.Queued{}
	for rows.Next() {
		var q model.Queued
		var session, det string
		var created sql.NullInt64
		if err := rows.Scan(&session, &q.ID, &q.Version, &q.Text, &det, &created, &q.State); err != nil {
			return nil, err
		}
		var d queuedDetail
		if err := json.Unmarshal([]byte(det), &d); err != nil {
			return nil, fmt.Errorf("store: queued message %s: %w", q.ID, err)
		}
		q.Mentions, q.Attachments, q.Refs, q.CreatedAt = d.Mentions, d.Attachments, d.Refs, fromMS(created)
		out[session] = append(out[session], q)
	}
	return out, rows.Err()
}

// UpdateQueued replaces a queued message, and deletes the draft references
// dropped, which it no longer carries.
func (s *Store) UpdateQueued(q model.Queued, dropped []string) error {
	d, err := queuedDetailOf(q)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changeOne(tx, `UPDATE queue SET version = ?, text = ?, detail = ?, state = ? WHERE id = ?`, q.Version, q.Text, d, string(q.State), q.ID); err != nil {
		return err
	}
	if err := deleteDrafts(tx, dropped); err != nil {
		return err
	}
	return tx.Commit()
}

// SwapQueued trades the places of two queued messages, keeping their new
// versions.
func (s *Store) SwapQueued(a, b model.Queued) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pa, pb int
	if err := tx.QueryRow(`SELECT position FROM queue WHERE id = ?`, a.ID).Scan(&pa); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT position FROM queue WHERE id = ?`, b.ID).Scan(&pb); err != nil {
		return err
	}
	if err := changeOne(tx, `UPDATE queue SET position = ?, version = ? WHERE id = ?`, pb, a.Version, a.ID); err != nil {
		return err
	}
	if err := changeOne(tx, `UPDATE queue SET position = ?, version = ? WHERE id = ?`, pa, b.Version, b.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveQueued takes messages out of the queue without sending them, with
// the draft references they carried: all of them or none.
func (s *Store) RemoveQueued(qs ...model.Queued) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range qs {
		if err := changeOne(tx, `DELETE FROM queue WHERE id = ?`, q.ID); err != nil {
			return err
		}
		if err := deleteDrafts(tx, q.Refs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoseSteering marks the queued messages a run left on their way into a
// turn: whether the Agent has them cannot be told any more.
func (s *Store) LoseSteering() error {
	_, err := s.db.Exec(`UPDATE queue SET state = ?, version = version + 1 WHERE state = ?`, string(model.QueuedUnknown), string(model.QueuedSteering))
	return err
}

// RecordSteered records the message queuedID of the queue as m, which joined
// a turn begun before (Message.TurnID): it leaves the queue in the same
// transaction.
func (s *Store) RecordSteered(sessionID string, m model.Message, queuedID string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	seq, err := appendMessage(tx, sessionID, m)
	if err != nil {
		return 0, err
	}
	if err := changeOne(tx, `DELETE FROM queue WHERE id = ? AND session_id = ?`, queuedID, sessionID); err != nil {
		return 0, err
	}
	return seq, tx.Commit()
}

func deleteDrafts(tx *sql.Tx, ids []string) error {
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM session_refs WHERE id = ? AND state = ?`, id, string(model.Draft)); err != nil {
			return err
		}
	}
	return nil
}

// changeOne runs a statement that must change exactly one queued message.
func changeOne(tx *sql.Tx, query string, args ...any) error {
	res, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("store: %d queued messages changed, not one", n)
	}
	return nil
}
