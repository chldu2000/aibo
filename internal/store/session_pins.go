package store

// SetPinned appends a new pin to its workspace's pinned group and returns
// its position. An existing pin keeps its position until it is moved.
func (s *Store) SetPinned(sessionID string, pinned bool) (int, error) {
	var position int
	err := s.db.QueryRow(`UPDATE sessions AS target
		SET pinned = ?, pin_position = CASE
			WHEN NOT ? THEN 0
			WHEN target.pinned THEN target.pin_position
			ELSE (SELECT COALESCE(MAX(pin_position), 0) + 1 FROM sessions
				WHERE workspace_id = target.workspace_id AND pinned = 1 AND archived = 0)
		END
		WHERE id = ? RETURNING pin_position`, pinned, pinned, sessionID).Scan(&position)
	return position, err
}

// SetSessionPinOrder rewrites the positions of one workspace's pinned
// sessions in a single transaction.
func (s *Store) SetSessionPinOrder(ids []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE sessions SET pin_position = ? WHERE id = ?`, i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetArchived archives a session and clears its pin, or brings it back.
func (s *Store) SetArchived(sessionID string, archived bool) error {
	_, err := s.db.Exec(`UPDATE sessions SET archived = ?,
		pinned = CASE WHEN ? THEN 0 ELSE pinned END,
		pin_position = CASE WHEN ? THEN 0 ELSE pin_position END
		WHERE id = ?`, archived, archived, archived, sessionID)
	return err
}

// ArchiveWorkspace archives and unpins every session of a workspace.
func (s *Store) ArchiveWorkspace(workspaceID string) error {
	_, err := s.db.Exec(`UPDATE sessions SET archived = 1, pinned = 0, pin_position = 0 WHERE workspace_id = ?`, workspaceID)
	return err
}
