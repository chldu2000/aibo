package store

import (
	"encoding/json"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// SetCheckpoint records the checkpoint of the files a turn began with, in
// the native session. A turn whose message is sent again keeps the first.
func (s *Store) SetCheckpoint(turnID, nativeSession, checkpoint string) error {
	_, err := s.db.Exec(`UPDATE turns SET checkpoint = ?, checkpoint_session = ? WHERE id = ? AND checkpoint = ''`, checkpoint, nativeSession, turnID)
	return err
}

// RollBack marks with m that a session's context went back. In its native
// session, when anew is false; else the next begins at the point at, or, nil,
// with an empty context.
func (s *Store) RollBack(sessionID string, m model.Marker, anew bool, at *agent.ForkPoint) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := addMarker(tx, sessionID, m); err != nil {
		return err
	}
	if anew {
		if err := addNativeSession(tx, sessionID, "", m.At); err != nil {
			return err
		}
	}
	var point any
	if at != nil {
		b, err := json.Marshal(at)
		if err != nil {
			return err
		}
		point = string(b)
	}
	if _, err := tx.Exec(`UPDATE sessions SET context_used = 0, context_size = 0, fork_point = ? WHERE id = ?`, point, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func addNativeSession(db execer, sessionID, nativeID string, t time.Time) error {
	if _, err := db.Exec(`INSERT INTO native_sessions (session_id, idx, native_id, started_at)
		VALUES (?, (SELECT count(*) FROM native_sessions WHERE session_id = ?), ?, ?)`, sessionID, sessionID, nativeID, ms(t)); err != nil {
		return err
	}
	// Where it was to branch off is of the one before.
	_, err := db.Exec(`UPDATE sessions SET fork_point = NULL WHERE id = ?`, sessionID)
	return err
}
