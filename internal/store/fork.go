package store

import (
	"encoding/json"
	"os"
	"path"

	"github.com/chldu2000/aibo/internal/model"
)

// Forked and side sessions.

// History is what a forked session starts with: copies, already named by
// their new session and turns. The messages keep their numbers; Refs, the
// references they delivered, are in the order of each message's.
type History struct {
	Messages []model.Message
	Turns    []model.Turn
	Markers  []model.Marker
	Refs     []model.Reference
}

// CreateFork stores a new session with its history, all or nothing.
func (s *Store) CreateFork(x model.Session, h History) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := createSession(tx, x); err != nil {
		return err
	}
	last := 0
	for _, m := range h.Messages {
		if err := insertMessage(tx, x.ID, m.Seq, m); err != nil {
			return err
		}
		last = max(last, m.Seq)
	}
	if _, err := tx.Exec(`UPDATE sessions SET next_seq = ? WHERE id = ?`, last+1, x.ID); err != nil {
		return err
	}
	for _, t := range h.Turns {
		if err := beginTurn(tx, x.ID, t); err != nil {
			return err
		}
		if err := endTurn(tx, t); err != nil {
			return err
		}
	}
	for _, m := range h.Markers {
		if err := addMarker(tx, x.ID, m); err != nil {
			return err
		}
	}
	for i, r := range h.Refs {
		if err := addReference(tx, r); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE session_refs SET message_seq = ?, position = ? WHERE id = ?`, r.MessageSeq, i, r.ID); err != nil {
			return err
		}
	}
	if len(x.ReadDirs) > 0 {
		b, err := json.Marshal(x.ReadDirs)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sessions SET read_dirs = ? WHERE id = ?`, string(b), x.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CopyAttachment copies an attachment's file into another session, and
// returns the copy's file name.
func (s *Store) CopyAttachment(file, sessionID string) (string, error) {
	p := s.AttachmentPath(file)
	if p == "" {
		return "", ErrBadAttachment
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return s.PutAttachment(sessionID, path.Ext(file), b)
}

// SaveSide makes a side session one like any other, or, archived, one kept
// only for the references to it.
func (s *Store) SaveSide(sessionID string, archived bool) error {
	_, err := s.db.Exec(`UPDATE sessions SET temporary = 0, read_only = 0, archived = ? WHERE id = ?`, archived, sessionID)
	return err
}

func originValue(o *model.Origin) any {
	if o == nil {
		return nil
	}
	b, err := json.Marshal(o)
	if err != nil {
		return nil
	}
	return string(b)
}
