package store

import (
	"fmt"
	"path/filepath"
	"time"
)

// migrations bring the schema from version i to i+1. Never edit one that
// has shipped; append a new one.
var migrations = []string{
	`CREATE TABLE workspaces (
		id         TEXT PRIMARY KEY,
		path       TEXT NOT NULL UNIQUE,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		id           TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL REFERENCES workspaces(id),
		agent        TEXT NOT NULL,
		model        TEXT NOT NULL DEFAULT '',
		title        TEXT NOT NULL DEFAULT '',
		title_manual INTEGER NOT NULL DEFAULT 0,
		created_at   INTEGER NOT NULL,
		active_at    INTEGER NOT NULL,
		next_seq     INTEGER NOT NULL DEFAULT 1
	);
	CREATE TABLE native_sessions (
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		idx        INTEGER NOT NULL,
		native_id  TEXT NOT NULL,
		started_at INTEGER NOT NULL,
		PRIMARY KEY (session_id, idx)
	);
	CREATE TABLE messages (
		session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		seq         INTEGER NOT NULL,
		kind        TEXT NOT NULL,
		state       TEXT NOT NULL,
		text        TEXT NOT NULL DEFAULT '',
		thinking    TEXT NOT NULL DEFAULT '',
		raw         TEXT,
		created_at  INTEGER NOT NULL,
		finished_at INTEGER,
		PRIMARY KEY (session_id, seq)
	);`,
	// References. A reference outlives its source session (reads then
	// say the source was deleted), but not its receiving session.
	`CREATE TABLE session_refs (
		id               TEXT PRIMARY KEY,
		source_id        TEXT NOT NULL,
		source_title     TEXT NOT NULL,
		source_agent     TEXT NOT NULL,
		source_workspace TEXT NOT NULL,
		from_seq         INTEGER NOT NULL,
		to_seq           INTEGER NOT NULL,
		count            INTEGER NOT NULL,
		target_id        TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		brief            TEXT NOT NULL,
		state            TEXT NOT NULL,
		message_seq      INTEGER,
		position         INTEGER NOT NULL DEFAULT 0,
		created_at       INTEGER NOT NULL
	);
	CREATE INDEX session_refs_target ON session_refs(target_id);
	CREATE TABLE ref_reads (
		ref_id   TEXT NOT NULL REFERENCES session_refs(id) ON DELETE CASCADE,
		from_seq INTEGER NOT NULL,
		to_seq   INTEGER NOT NULL,
		at       INTEGER NOT NULL
	);
	CREATE INDEX ref_reads_ref ON ref_reads(ref_id);`,
	// What a message has besides text: a tool call, a plan, a subagent's
	// messages.
	`ALTER TABLE messages ADD COLUMN detail TEXT;`,
	// Approval levels and the rules allowed for the rest of a session.
	`ALTER TABLE sessions ADD COLUMN approval_level TEXT NOT NULL DEFAULT 'ask';
	ALTER TABLE sessions ADD COLUMN rules TEXT;`,
	// Markers of compactions and context resets, between messages.
	`CREATE TABLE markers (
		session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		after_seq   INTEGER NOT NULL,
		kind        TEXT NOT NULL,
		trigger     TEXT NOT NULL DEFAULT '',
		pre_tokens  INTEGER NOT NULL DEFAULT 0,
		post_tokens INTEGER NOT NULL DEFAULT 0,
		at          INTEGER NOT NULL
	);
	CREATE INDEX markers_session ON markers(session_id);`,
	// The user's settings.
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	// Archived sessions, removed workspaces.
	`ALTER TABLE sessions ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE workspaces ADD COLUMN removed INTEGER NOT NULL DEFAULT 0;`,
	// Other workspaces a session may read.
	`ALTER TABLE sessions ADD COLUMN read_dirs TEXT;`,
	// A session's reasoning effort, beside its model.
	`ALTER TABLE sessions ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';`,
	// Approval levels become the Agents' own modes (ADR 0003):
	// the column keeps its name. Codex's ask and edits were the same.
	`UPDATE sessions SET approval_level = CASE approval_level
		WHEN 'ask' THEN 'default' WHEN 'edits' THEN 'acceptEdits' WHEN 'auto' THEN 'bypassPermissions' ELSE approval_level END
		WHERE agent = 'claude';
	UPDATE sessions SET approval_level = CASE approval_level
		WHEN 'ask' THEN 'ask-for-approval' WHEN 'edits' THEN 'ask-for-approval' WHEN 'auto' THEN 'full-access' ELSE approval_level END
		WHERE agent = 'codex';`,
	// How long a turn took, and whether it was stopped, at its end.
	`ALTER TABLE markers ADD COLUMN took_ms INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE markers ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;`,
	// Sidebar order, with the newest workspaces first in existing databases.
	`ALTER TABLE workspaces ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
	WITH ranked AS (
		SELECT id, ROW_NUMBER() OVER (ORDER BY created_at DESC, rowid DESC) AS position
		FROM workspaces
	)
	UPDATE workspaces SET position = ranked.position FROM ranked WHERE workspaces.id = ranked.id;`,
	// Session pins in the sidebar.
	`ALTER TABLE sessions ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;`,
	// Manual pin order starts with the previous activity order.
	`ALTER TABLE sessions ADD COLUMN pin_position INTEGER NOT NULL DEFAULT 0;
	WITH ranked AS (
		SELECT id, ROW_NUMBER() OVER (
			PARTITION BY workspace_id ORDER BY active_at DESC, created_at DESC, id
		) AS position
		FROM sessions WHERE pinned = 1 AND archived = 0
	)
	UPDATE sessions SET pin_position = ranked.position FROM ranked WHERE sessions.id = ranked.id;`,
	`ALTER TABLE sessions ADD COLUMN collaboration_mode TEXT NOT NULL DEFAULT '';`,
	// Latest Agent context usage, in tokens.
	`ALTER TABLE sessions ADD COLUMN context_used INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sessions ADD COLUMN context_size INTEGER NOT NULL DEFAULT 0;`,
	// Turns, which messages name, and how far the user's messages got.
	// Messages from before keep both empty.
	`CREATE TABLE turns (
		id            TEXT PRIMARY KEY,
		session_id    TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		native_id     TEXT NOT NULL DEFAULT '',
		started_at    INTEGER NOT NULL,
		ended_at      INTEGER,
		reason        TEXT NOT NULL DEFAULT '',
		native_reason TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX turns_session ON turns(session_id);
	ALTER TABLE messages ADD COLUMN turn_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE messages ADD COLUMN delivery TEXT NOT NULL DEFAULT '';
	ALTER TABLE messages ADD COLUMN delivery_by TEXT NOT NULL DEFAULT '';`,
	// The sessions' queues of messages to send (queue.go).
	`CREATE TABLE queue (
		id         TEXT PRIMARY KEY,
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		position   INTEGER NOT NULL,
		version    INTEGER NOT NULL,
		text       TEXT NOT NULL,
		detail     TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX queue_session ON queue(session_id, position);`,
	// Queued messages handed over to join a running turn (model.QueuedState).
	`ALTER TABLE queue ADD COLUMN state TEXT NOT NULL DEFAULT '';`,
	// Forks and side sessions (fork.go), and where turns ended natively.
	`ALTER TABLE sessions ADD COLUMN origin TEXT;
	ALTER TABLE sessions ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sessions ADD COLUMN read_only INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE turns ADD COLUMN native_session TEXT NOT NULL DEFAULT '';
	ALTER TABLE turns ADD COLUMN boundary TEXT NOT NULL DEFAULT '';
	ALTER TABLE session_refs ADD COLUMN origin_id TEXT NOT NULL DEFAULT '';`,
	// Going back (rollback.go): the checkpoints of the files that the turns
	// began with, the markers of what was gone back over, and where a
	// session's next native session branches off for it.
	`ALTER TABLE turns ADD COLUMN checkpoint TEXT NOT NULL DEFAULT '';
	ALTER TABLE turns ADD COLUMN checkpoint_session TEXT NOT NULL DEFAULT '';
	ALTER TABLE markers ADD COLUMN from_seq INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE markers ADD COLUMN files INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE markers ADD COLUMN skipped INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sessions ADD COLUMN fork_point TEXT;`,
	// The goal the Agent keeps working at (goal.go).
	`ALTER TABLE sessions ADD COLUMN goal TEXT;`,
	// Imported sessions (imports.go): where each came from, which messages
	// each import brought and their places in the native history, what is
	// missing, the summaries of compactions; and up to where a session holds
	// its native session's history.
	`CREATE TABLE imports (
		session_id   TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
		agent        TEXT NOT NULL,
		store        TEXT NOT NULL,
		client       TEXT NOT NULL,
		native_id    TEXT NOT NULL,
		title        TEXT NOT NULL,
		created_at   INTEGER,
		active_at    INTEGER,
		imported_at  INTEGER NOT NULL
	);
	CREATE TABLE import_spans (
		session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		native_id    TEXT NOT NULL,
		first_seq    INTEGER NOT NULL,
		native_first INTEGER NOT NULL,
		count        INTEGER NOT NULL,
		at           INTEGER NOT NULL,
		PRIMARY KEY (session_id, first_seq)
	);
	CREATE TABLE import_gaps (
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		after_seq  INTEGER NOT NULL,
		kind       TEXT NOT NULL,
		native     TEXT NOT NULL,
		at         INTEGER
	);
	CREATE INDEX import_gaps_session ON import_gaps(session_id);
	CREATE TABLE import_summaries (
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		after_seq  INTEGER NOT NULL,
		text       TEXT NOT NULL
	);
	CREATE INDEX import_summaries_session ON import_summaries(session_id);
	CREATE TABLE history_marks (
		session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
		native_id  TEXT NOT NULL,
		boundary   TEXT NOT NULL,
		version    TEXT NOT NULL,
		last_seq   INTEGER NOT NULL
	);
	CREATE INDEX native_sessions_native ON native_sessions(native_id);`,
	// The other Agents known, at an import, to name the same store: a session
	// begun with one later is checked against it as well.
	`ALTER TABLE imports ADD COLUMN same_store TEXT NOT NULL DEFAULT '';`,
}

// backupBeforeUpgrade copies the database of an older schema, before
// it is upgraded, to aibo.db.v<version>-<time>.bak beside it.
func (s *Store) backupBeforeUpgrade(dir string) error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v == 0 || v >= len(migrations) {
		return nil
	}
	// The whole database in its file, the WAL emptied into it.
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	name := fmt.Sprintf("%s.v%d-%s.bak", DBFile, v, time.Now().Format("20060102-150405"))
	if _, err := s.db.Exec(`VACUUM INTO ?`, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("store: backing up before the upgrade: %w", err)
	}
	return nil
}

// SchemaVersion is the schema version this build writes.
func SchemaVersion() int { return len(migrations) }

func (s *Store) migrate() error { return s.migrateTo(len(migrations)) }

// migrateTo brings the schema up to version to (for tests: an older
// database).
func (s *Store) migrateTo(to int) error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("store: database schema version %d is newer than this aibo understands (%d)", v, len(migrations))
	}
	for ; v < to; v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
