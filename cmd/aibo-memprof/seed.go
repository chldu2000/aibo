package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// seedEpoch is when the seeded sessions say they were made: the same in
// every run.
var seedEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// errHasData is returned for a directory with a database: seeding never
// adds to anyone's data.
var errHasData = errors.New("the directory has a database already: seed a new, empty one")

// seed writes the scenarios' fixed data to a new data directory: a
// workspace inside it, and the sessions of memprof.SeedSessions with their
// messages, alternately the user's and the fake Agent's.
func seed(dir string, p memprof.ScenarioParams) error {
	if _, err := os.Stat(filepath.Join(dir, store.DBFile)); err == nil {
		return fmt.Errorf("%s: %w", dir, errHasData)
	}
	ws := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return err
	}
	st, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.AddWorkspace(model.Workspace{ID: memprof.SeedWorkspaceID, Path: ws, CreatedAt: seedEpoch}); err != nil {
		return err
	}
	for n, s := range memprof.SeedSessions(p) {
		at := seedEpoch.Add(time.Duration(n) * time.Hour)
		x := model.Session{ID: s.ID, WorkspaceID: memprof.SeedWorkspaceID, Agent: agent.Kind(memprof.SeedAgent), Title: s.Title, CreatedAt: at, ActiveAt: at}
		if err := st.CreateSession(x); err != nil {
			return err
		}
		for i := range s.Messages {
			kind := model.UserMessage
			if i%2 == 1 {
				kind = model.AgentReply
			}
			t := at.Add(time.Duration(i) * time.Second)
			m := model.Message{Kind: kind, State: model.Done, Text: memprof.SeedText(s.ID, i, p.MessageBytes), CreatedAt: t, FinishedAt: t}
			if _, err := st.AppendMessage(s.ID, m); err != nil {
				return err
			}
		}
	}
	return nil
}
