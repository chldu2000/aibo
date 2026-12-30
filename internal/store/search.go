package store

// SearchMessages returns the sessions with messages containing text (in
// any case, for Latin letters), with the first such message's text.
func (s *Store) SearchMessages(text string) (map[string]string, error) {
	// One row a session: with min(), SQLite takes the bare text from the
	// row of the least seq.
	rows, err := s.db.Query(`SELECT session_id, text, min(seq) FROM messages WHERE instr(lower(text), lower(?)) > 0 GROUP BY session_id`, text)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, t string
		var seq int
		if err := rows.Scan(&id, &t, &seq); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}
