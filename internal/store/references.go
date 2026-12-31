package store

import (
	"database/sql"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// AddReference stores a new reference.
func (s *Store) AddReference(r model.Reference) error {
	return addReference(s.db, r)
}

func addReference(db execer, r model.Reference) error {
	_, err := db.Exec(`INSERT INTO session_refs (id, source_id, source_title, source_agent, source_workspace, from_seq, to_seq, count, target_id, brief, state, created_at, origin_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.SourceID, r.SourceTitle, string(r.SourceAgent), r.SourceWorkspace, r.From, r.To, r.Count, r.TargetID, r.Brief, string(r.State), ms(r.CreatedAt), r.OriginID)
	return err
}

// DeleteDraft deletes a reference that has not been delivered.
func (s *Store) DeleteDraft(id string) error {
	_, err := s.db.Exec(`DELETE FROM session_refs WHERE id = ? AND state = ?`, id, string(model.Draft))
	return err
}

// AddRead records a read of a reference.
func (s *Store) AddRead(refID string, read model.ReferenceRead) error {
	_, err := s.db.Exec(`INSERT INTO ref_reads (ref_id, from_seq, to_seq, at) VALUES (?, ?, ?, ?)`, refID, read.From, read.To, ms(read.At))
	return err
}

// References returns every reference, with its reads, oldest first.
func (s *Store) References() ([]model.Reference, error) {
	rows, err := s.db.Query(`SELECT id, source_id, source_title, source_agent, source_workspace, from_seq, to_seq, count, target_id, brief, state, message_seq, created_at, origin_id FROM session_refs ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	var out []model.Reference
	index := map[string]int{}
	for rows.Next() {
		var r model.Reference
		var agentKind, state string
		var msgSeq sql.NullInt64
		var created sql.NullInt64
		if err := rows.Scan(&r.ID, &r.SourceID, &r.SourceTitle, &agentKind, &r.SourceWorkspace, &r.From, &r.To, &r.Count, &r.TargetID, &r.Brief, &state, &msgSeq, &created, &r.OriginID); err != nil {
			rows.Close()
			return nil, err
		}
		r.SourceAgent, r.State = agent.Kind(agentKind), model.ReferenceState(state)
		r.MessageSeq, r.CreatedAt = int(msgSeq.Int64), fromMS(created)
		index[r.ID] = len(out)
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	reads, err := s.db.Query(`SELECT ref_id, from_seq, to_seq, at FROM ref_reads ORDER BY at, rowid`)
	if err != nil {
		return nil, err
	}
	defer reads.Close()
	for reads.Next() {
		var id string
		var rd model.ReferenceRead
		var at sql.NullInt64
		if err := reads.Scan(&id, &rd.From, &rd.To, &at); err != nil {
			return nil, err
		}
		rd.At = fromMS(at)
		if i, ok := index[id]; ok {
			out[i].Reads = append(out[i].Reads, rd)
		}
	}
	return out, reads.Err()
}
