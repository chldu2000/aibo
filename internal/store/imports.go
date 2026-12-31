package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Imported sessions. The caller reads the native history first, holding
// nothing here; each method that writes checks again, in its transaction,
// that what the caller went by still holds.

var (
	// ErrHistoryMoved is returned when the session got messages, another
	// native session or another mark since the caller read its mark. Nothing
	// was kept: check the native history again.
	ErrHistoryMoved = errors.New("store: the session changed since its history was compared")
	// ErrHistoryUnplaced is returned when a changed message of the native
	// history was not imported, so that which message it is here is unknown.
	// Nothing was kept.
	ErrHistoryUnplaced = errors.New("store: a changed message of the native history has no known place in the session")
)

// ManagedError is returned instead of importing a native session, or giving
// it to a session, when another one, SessionID, has or had it already.
type ManagedError struct{ SessionID string }

func (e *ManagedError) Error() string {
	return fmt.Sprintf("store: the native session belongs to session %q already", e.SessionID)
}

// ImportedHistory is a part of a native history, numbered by it: Messages one
// after another, the others' AfterSeq by the same numbers. The store gives
// the session's own.
type ImportedHistory struct {
	Messages  []model.Message
	Markers   []model.Marker
	Gaps      []model.ImportGap
	Summaries []model.ImportSummary
}

// NewImport is a session to import.
type NewImport struct {
	// Session has its Import set, of the same Agent. Its NativeIDs are not
	// looked at. ReadOnly keeps it from being continued.
	Session model.Session
	// History is the whole native history, from message 1.
	History ImportedHistory
	// Boundary and Version are the end of History (model.HistoryMark).
	Boundary string
	Version  agent.HistoryVersion
	// SameStore is as in model.NativeRef. It is kept, for the sessions begun
	// with those Agents later.
	SameStore []agent.Kind
	// Snapshot is a read-only copy, as of a branch that conflicts with the
	// session that has the native session. It is not bound to that one, so
	// neither is a hindrance to the other, and it is never added to.
	Snapshot bool
}

// ImportSession stores an imported session with its native session, all or
// nothing. It returns a *ManagedError when a session has the native session
// already. Those only suspected (FindNative) are no hindrance.
func (s *Store) ImportSession(n NewImport) error {
	x, from := n.Session, n.Session.Import
	switch {
	case from == nil || from.NativeID == "" || from.Source.Agent != x.Agent:
		return errors.New("store: an imported session needs its source, of its own Agent")
	case len(n.History.Messages) == 0 || n.History.Messages[0].Seq != 1:
		return errors.New("store: an imported history begins with message 1")
	case n.Snapshot && !x.ReadOnly:
		return errors.New("store: a snapshot is read-only")
	case !n.Snapshot && n.Boundary == "":
		return errors.New("store: an imported history needs its boundary")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Writing first takes the database's write lock: no other process can
	// bind the native session between the check and the commit.
	if err := createSession(tx, x); err != nil {
		return err
	}
	if !n.Snapshot {
		found, err := findNative(tx, model.NativeRef{Source: from.Source, ID: from.NativeID, SameStore: n.SameStore})
		if err != nil {
			return err
		}
		if found.Bound != "" {
			return &ManagedError{SessionID: found.Bound}
		}
		if err := addNativeSession(tx, x.ID, from.NativeID, from.At); err != nil {
			return err
		}
	}
	same := ""
	if len(n.SameStore) > 0 {
		b, err := json.Marshal(n.SameStore)
		if err != nil {
			return err
		}
		same = string(b)
	}
	if _, err := tx.Exec(`INSERT INTO imports (session_id, agent, store, client, native_id, title, created_at, active_at, imported_at, same_store) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, string(from.Source.Agent), from.Source.Store, from.Source.Client, from.NativeID, from.Title, knownTime(from.CreatedAt), knownTime(from.ActiveAt), ms(from.At), same); err != nil {
		return err
	}
	last, err := addImported(tx, x.ID, from.NativeID, from.At, 0, n.History)
	if err != nil {
		return err
	}
	if !n.Snapshot {
		if err := putMark(tx, x.ID, model.HistoryMark{NativeID: from.NativeID, Boundary: n.Boundary, Version: n.Version, LastSeq: last}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// HistoryAppend is what a session's native history has after its mark.
type HistoryAppend struct {
	// From is the mark the history was compared with, as HistoryMark
	// returned it.
	From model.HistoryMark
	// History is what is new; it may be empty.
	History ImportedHistory
	// Updated are tool calls from before the mark as they are now, by the
	// native history's numbers.
	Updated []model.Message
	// Boundary and Version are the new mark's.
	Boundary string
	Version  agent.HistoryVersion
	// At is when it is imported, ActiveAt the source's last activity, zero
	// when unknown.
	At, ActiveAt time.Time
}

// HistoryAppended is what became of a HistoryAppend.
type HistoryAppended struct {
	// Mark is the session's new one.
	Mark model.HistoryMark
	// Kept are the session's messages left as they were though Updated had
	// them: a reference covers them, and what it shows must not change.
	Kept []int
}

// AppendHistory adds what is new in a session's native history, and moves its
// mark, all or nothing. The messages there keep their numbers, and the
// session its title. ErrHistoryMoved and ErrHistoryUnplaced say why nothing
// was added.
func (s *Store) AppendHistory(sessionID string, a HistoryAppend) (HistoryAppended, error) {
	if a.Boundary == "" {
		return HistoryAppended{}, errors.New("store: an imported history needs its boundary")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return HistoryAppended{}, err
	}
	defer tx.Rollback()
	last, native, err := checkMark(tx, sessionID, a.From)
	if err != nil {
		return HistoryAppended{}, err
	}
	if a.From.NativeID == "" || a.From.NativeID != native || a.From.LastSeq != last {
		return HistoryAppended{}, ErrHistoryMoved
	}
	var out HistoryAppended
	for _, m := range a.Updated {
		seq, err := importedSeq(tx, sessionID, native, m.Seq)
		if err != nil {
			return HistoryAppended{}, err
		}
		if seq == 0 {
			return HistoryAppended{}, ErrHistoryUnplaced
		}
		kept, err := updateImported(tx, sessionID, seq, m)
		if err != nil {
			return HistoryAppended{}, err
		}
		if kept {
			out.Kept = append(out.Kept, seq)
		}
	}
	if last, err = addImported(tx, sessionID, native, a.At, last, a.History); err != nil {
		return HistoryAppended{}, err
	}
	if !a.ActiveAt.IsZero() {
		if _, err := tx.Exec(`UPDATE sessions SET active_at = max(active_at, ?) WHERE id = ?`, ms(a.ActiveAt), sessionID); err != nil {
			return HistoryAppended{}, err
		}
	}
	out.Mark = model.HistoryMark{NativeID: native, Boundary: a.Boundary, Version: a.Version, LastSeq: last}
	if err := putMark(tx, sessionID, out.Mark); err != nil {
		return HistoryAppended{}, err
	}
	if err := tx.Commit(); err != nil {
		return HistoryAppended{}, err
	}
	return out, nil
}

// HistoryMark returns a session's mark, the zero one when it has none.
func (s *Store) HistoryMark(sessionID string) (model.HistoryMark, error) {
	return readMark(s.db, sessionID)
}

// SetHistoryMark moves a session's mark without adding messages, as after a
// turn aibo ran: the session holds them already. from is the mark before, as
// HistoryMark returned it. It returns ErrHistoryMoved unless to is of the
// session's current native session and last message.
func (s *Store) SetHistoryMark(sessionID string, from, to model.HistoryMark) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	last, native, err := checkMark(tx, sessionID, from)
	if err != nil {
		return err
	}
	if to.Boundary == "" || to.NativeID == "" || to.NativeID != native || to.LastSeq != last {
		return ErrHistoryMoved
	}
	if err := putMark(tx, sessionID, to); err != nil {
		return err
	}
	return tx.Commit()
}

// ImportNotes returns what is known of a session's imported messages.
func (s *Store) ImportNotes(sessionID string) (model.ImportNotes, error) {
	var out model.ImportNotes
	err := eachRow(s.db, `SELECT first_seq, first_seq + count - 1, at FROM import_spans WHERE session_id = ? ORDER BY first_seq`, func(rows *sql.Rows) error {
		var v model.ImportSpan
		var at sql.NullInt64
		if err := rows.Scan(&v.From, &v.To, &at); err != nil {
			return err
		}
		v.At = fromMS(at)
		out.Spans = append(out.Spans, v)
		return nil
	}, sessionID)
	if err != nil {
		return model.ImportNotes{}, err
	}
	err = eachRow(s.db, `SELECT after_seq, kind, native, at FROM import_gaps WHERE session_id = ? ORDER BY after_seq, rowid`, func(rows *sql.Rows) error {
		var v model.ImportGap
		var kind string
		var at sql.NullInt64
		if err := rows.Scan(&v.AfterSeq, &kind, &v.Native, &at); err != nil {
			return err
		}
		v.Kind, v.At = agent.HistoryGapKind(kind), fromMS(at)
		out.Gaps = append(out.Gaps, v)
		return nil
	}, sessionID)
	if err != nil {
		return model.ImportNotes{}, err
	}
	err = eachRow(s.db, `SELECT after_seq, text FROM import_summaries WHERE session_id = ? ORDER BY after_seq, rowid`, func(rows *sql.Rows) error {
		var v model.ImportSummary
		if err := rows.Scan(&v.AfterSeq, &v.Text); err != nil {
			return err
		}
		out.Summaries = append(out.Summaries, v)
		return nil
	}, sessionID)
	if err != nil {
		return model.ImportNotes{}, err
	}
	return out, nil
}

// FindNative looks for a native session among all that the sessions of every
// workspace have had. Temporary sessions are among them.
func (s *Store) FindNative(ref model.NativeRef) (model.NativeMatches, error) {
	return findNative(s.db, ref)
}

// querier is the database, or a transaction of it.
type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func eachRow(db querier, query string, scan func(*sql.Rows) error, args ...any) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func findNative(db querier, ref model.NativeRef) (model.NativeMatches, error) {
	var out model.NativeMatches
	if ref.ID == "" {
		return out, nil // reported by no Agent yet
	}
	err := eachRow(db, `SELECT x.id, x.agent, COALESCE(i.store, ''), COALESCE(i.same_store, '') FROM sessions x LEFT JOIN imports i ON i.session_id = x.id
		WHERE x.id IN (SELECT session_id FROM native_sessions WHERE native_id = ?)
		ORDER BY x.active_at DESC, x.rowid DESC`, func(rows *sql.Rows) error {
		var id, kind, space, kinds string
		if err := rows.Scan(&id, &kind, &space, &kinds); err != nil {
			return err
		}
		sharing, err := kindsOf(kinds)
		if err != nil {
			return err
		}
		same := agent.Kind(kind) == ref.Source.Agent ||
			ref.Source.Store != "" && (space == ref.Source.Store || slices.Contains(ref.SameStore, agent.Kind(kind))) ||
			// Told at the import of the other, when ref's own store is not known.
			ref.Source.Store == "" && space != "" && slices.Contains(sharing, ref.Source.Agent)
		switch {
		case !same:
			out.Suspected = append(out.Suspected, id)
		case out.Bound == "":
			out.Bound = id
		}
		return nil
	}, ref.ID)
	if err != nil {
		return model.NativeMatches{}, err
	}
	return out, nil
}

// kindsOf reads imports.same_store.
func kindsOf(raw string) ([]agent.Kind, error) {
	if raw == "" {
		return nil, nil
	}
	var out []agent.Kind
	err := json.Unmarshal([]byte(raw), &out)
	return out, err
}

// bindNative gives a session the native session its Agent began or went on
// in, or returns a *ManagedError when another certainly has or had it. One
// the session had before is its own to go back to. The transaction has
// written already, as in ImportSession.
func bindNative(tx *sql.Tx, sessionID, nativeID string, t time.Time) error {
	if nativeID != "" {
		var kind, space, kinds string
		var own bool
		err := tx.QueryRow(`SELECT x.agent, COALESCE(i.store, ''), COALESCE(i.same_store, ''),
			EXISTS (SELECT 1 FROM native_sessions WHERE session_id = x.id AND native_id = ?)
			FROM sessions x LEFT JOIN imports i ON i.session_id = x.id WHERE x.id = ?`, nativeID, sessionID).Scan(&kind, &space, &kinds, &own)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: no session %q", sessionID)
		}
		if err != nil {
			return err
		}
		if !own {
			sharing, err := kindsOf(kinds)
			if err != nil {
				return err
			}
			found, err := findNative(tx, model.NativeRef{Source: agent.HistorySource{Agent: agent.Kind(kind), Store: space}, ID: nativeID, SameStore: sharing})
			if err != nil {
				return err
			}
			if found.Bound != "" {
				return &ManagedError{SessionID: found.Bound}
			}
		}
	}
	return addNativeSession(tx, sessionID, nativeID, t)
}

// imports returns where the imported sessions came from, by session.
func (s *Store) imports() (map[string]*model.Import, error) {
	out := map[string]*model.Import{}
	err := eachRow(s.db, `SELECT session_id, agent, store, client, native_id, title, created_at, active_at, imported_at FROM imports`, func(rows *sql.Rows) error {
		var v model.Import
		var id, kind string
		var created, active, at sql.NullInt64
		if err := rows.Scan(&id, &kind, &v.Source.Store, &v.Source.Client, &v.NativeID, &v.Title, &created, &active, &at); err != nil {
			return err
		}
		v.Source.Agent = agent.Kind(kind)
		v.CreatedAt, v.ActiveAt, v.At = fromMS(created), fromMS(active), fromMS(at)
		out[id] = &v
		return nil
	})
	return out, err
}

// checkMark returns a session's last message and current native session, once
// its mark is still from. It writes first, as ImportSession does.
func checkMark(tx *sql.Tx, sessionID string, from model.HistoryMark) (last int, native string, err error) {
	err = tx.QueryRow(`UPDATE sessions SET next_seq = next_seq WHERE id = ? RETURNING next_seq - 1`, sessionID).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", fmt.Errorf("store: no session %q", sessionID)
	}
	if err != nil {
		return 0, "", err
	}
	now, err := readMark(tx, sessionID)
	if err != nil {
		return 0, "", err
	}
	if now != from {
		return 0, "", ErrHistoryMoved
	}
	err = tx.QueryRow(`SELECT native_id FROM native_sessions WHERE session_id = ? ORDER BY idx DESC LIMIT 1`, sessionID).Scan(&native)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, "", err
	}
	return last, native, nil
}

func readMark(db querier, sessionID string) (model.HistoryMark, error) {
	var m model.HistoryMark
	var version string
	err := db.QueryRow(`SELECT native_id, boundary, version, last_seq FROM history_marks WHERE session_id = ?`, sessionID).
		Scan(&m.NativeID, &m.Boundary, &version, &m.LastSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return model.HistoryMark{}, nil
	}
	if err != nil {
		return model.HistoryMark{}, err
	}
	m.Version = agent.HistoryVersion(version)
	return m, nil
}

func putMark(db execer, sessionID string, m model.HistoryMark) error {
	_, err := db.Exec(`INSERT INTO history_marks (session_id, native_id, boundary, version, last_seq) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET native_id = excluded.native_id, boundary = excluded.boundary, version = excluded.version, last_seq = excluded.last_seq`,
		sessionID, m.NativeID, m.Boundary, string(m.Version), m.LastSeq)
	return err
}

// addImported adds a part of a native history after the session's message
// last, and returns its last message then.
func addImported(tx *sql.Tx, sessionID, nativeID string, at time.Time, last int, h ImportedHistory) (int, error) {
	first := math.MaxInt // the native number of the first new message
	if len(h.Messages) > 0 {
		first = h.Messages[0].Seq
	}
	for i, m := range h.Messages {
		if m.Seq != first+i {
			return 0, fmt.Errorf("store: imported message %d follows %d", m.Seq, first+i-1)
		}
		if err := checkImported(m); err != nil {
			return 0, err
		}
		if err := insertMessage(tx, sessionID, last+1+i, m); err != nil {
			return 0, err
		}
	}
	end := last + len(h.Messages)
	if len(h.Messages) > 0 {
		if _, err := tx.Exec(`UPDATE sessions SET next_seq = ? WHERE id = ?`, end+1, sessionID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO import_spans (session_id, native_id, first_seq, native_first, count, at) VALUES (?, ?, ?, ?, ?, ?)`,
			sessionID, nativeID, last+1, first, len(h.Messages), ms(at)); err != nil {
			return 0, err
		}
	}
	// place is the session's number for a native one. What is after a
	// message that was not imported, as one of a turn aibo ran, goes after
	// the last before this part: that is when it became known.
	place := func(native int) (int, error) {
		if native >= first {
			if native-first >= len(h.Messages) {
				return 0, fmt.Errorf("store: imported message %d does not exist", native)
			}
			return last + 1 + native - first, nil
		}
		seq, err := importedSeq(tx, sessionID, nativeID, native)
		if err == nil && seq == 0 {
			seq = last
		}
		return seq, err
	}
	for _, m := range h.Markers {
		seq, err := place(m.AfterSeq)
		if err != nil {
			return 0, err
		}
		m.AfterSeq = seq
		if err := addMarker(tx, sessionID, m); err != nil {
			return 0, err
		}
	}
	for _, g := range h.Gaps {
		seq, err := place(g.AfterSeq)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO import_gaps (session_id, after_seq, kind, native, at) VALUES (?, ?, ?, ?, ?)`,
			sessionID, seq, string(g.Kind), g.Native, knownTime(g.At)); err != nil {
			return 0, err
		}
	}
	for _, v := range h.Summaries {
		seq, err := place(v.AfterSeq)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO import_summaries (session_id, after_seq, text) VALUES (?, ?, ?)`, sessionID, seq, v.Text); err != nil {
			return 0, err
		}
	}
	return end, nil
}

// importedSeq is the session's number of a message of the native session's
// history, 0 when it was not imported.
func importedSeq(db querier, sessionID, nativeID string, native int) (int, error) {
	var seq int
	err := db.QueryRow(`SELECT first_seq + ? - native_first FROM import_spans
		WHERE session_id = ? AND native_id = ? AND ? >= native_first AND ? < native_first + count`,
		native, sessionID, nativeID, native, native).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// updateImported replaces an imported tool call, unless a reference covers
// it.
func updateImported(tx *sql.Tx, sessionID string, seq int, m model.Message) (kept bool, err error) {
	if m.Kind != model.ToolCall || m.Tool == nil {
		return false, fmt.Errorf("store: imported message %d is no tool call, and cannot change", m.Seq)
	}
	if err := checkImported(m); err != nil {
		return false, err
	}
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM session_refs WHERE source_id = ? AND from_seq <= ? AND to_seq >= ?)`, sessionID, seq, seq).Scan(&kept); err != nil || kept {
		return kept, err
	}
	res, err := tx.Exec(`UPDATE messages SET state = ?, finished_at = ?, detail = ? WHERE session_id = ? AND seq = ? AND kind = ?`,
		string(m.State), finished(m), detailOf(m), sessionID, seq, string(model.ToolCall))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return false, err
	} else if n != 1 {
		return false, ErrHistoryUnplaced
	}
	return false, nil
}

// checkImported refuses a message that would wait for more, or be kept
// without its tool call, as one that does not encode is.
func checkImported(m model.Message) error {
	if !m.State.Ended() {
		return fmt.Errorf("store: imported message %d has not ended", m.Seq)
	}
	if m.Tool != nil && detailOf(m) == nil {
		return fmt.Errorf("store: imported message %d cannot be encoded", m.Seq)
	}
	return nil
}

// knownTime is t for a column that is NULL when it is unknown.
func knownTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return ms(t)
}
