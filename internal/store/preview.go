package store

import (
	"strings"

	"github.com/chldu2000/aibo/internal/model"
)

// LastWords reads only the text needed by the sidebar, without loading
// the session's tools, raw events or earlier messages into the workbench.
func (s *Store) LastWords(id string) (string, error) {
	rows, err := s.db.Query(`SELECT text FROM messages WHERE session_id = ? AND kind IN (?, ?) AND text <> '' ORDER BY seq DESC`,
		id, string(model.UserMessage), string(model.AgentReply))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return "", err
		}
		if strings.TrimSpace(text) != "" {
			return text, nil
		}
	}
	return "", rows.Err()
}
