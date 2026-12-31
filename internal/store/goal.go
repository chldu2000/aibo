package store

import (
	"encoding/json"

	"github.com/chldu2000/aibo/internal/agent"
)

// SetGoal stores a session's goal, nil for none.
func (s *Store) SetGoal(sessionID string, g *agent.Goal) error {
	var goal any
	if g != nil {
		b, err := json.Marshal(g)
		if err != nil {
			return err
		}
		goal = string(b)
	}
	_, err := s.db.Exec(`UPDATE sessions SET goal = ? WHERE id = ?`, goal, sessionID)
	return err
}
