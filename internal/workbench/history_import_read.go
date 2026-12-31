package workbench

import (
	"context"
	"fmt"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// historyReading is a native session read whole. What it was read from may
// have changed since: historyHolds tells, before anything of it is stored.
type historyReading struct {
	source   *historySource
	support  agent.HistorySupport
	session  agent.HistorySession
	version  agent.HistoryVersion
	timeline HistoryTimeline
}

// readHistory reads the native session id, written as its source does, and
// checks by the workbench's own rules that it is that one and of the
// workspace. Whether a session has it already is not looked at. w.mu must not
// be held.
func (w *Workbench) readHistory(ctx context.Context, workspaceID string, kind agent.Kind, id string) (*historyReading, error) {
	if !nativeIDForm(id) {
		return nil, ErrNativeIDForm
	}
	src := &historySource{ctx: ctx, choice: HistoryChoice{WorkspaceID: workspaceID, Agent: kind}}
	support, err := w.openHistorySource(ctx, src)
	if err != nil {
		return nil, err
	}
	var n HistoryNormalizer
	res, err := src.provider.ReadHistory(ctx, agent.HistoryRef{ID: id, Workspace: src.path}, n.Add)
	if err != nil {
		return nil, err
	}
	switch s := res.Session; {
	case s.ID != id:
		return nil, fmt.Errorf("%w: another session was read", agent.ErrHistoryUnreliable)
	case s.Source.Agent != kind:
		return nil, fmt.Errorf("%w: its source is not the Agent asked", agent.ErrHistoryUnreliable)
	case res.Version == "":
		return nil, fmt.Errorf("%w: it has no version", agent.ErrHistoryUnreliable)
	case !isOneOf(src.dirs, s.Workspace):
		return nil, agent.ErrHistoryWorkspace
	}
	t, err := n.Timeline()
	if err != nil {
		return nil, err
	}
	return &historyReading{source: src, support: support, session: res.Session, version: res.Version, timeline: t}, nil
}

// historyHolds is why what was read from src may no longer be stored, or nil:
// the workspace or the Agent changed since. w.mu is held.
func (w *Workbench) historyHolds(src *historySource) error {
	ws, ok := w.workspace(src.choice.WorkspaceID)
	a := w.agent(src.choice.Agent)
	provider, _ := agent.HistoryOf(a)
	switch {
	case w.closing:
		return errWorkbenchClosing
	case !ok || ws.Removed:
		return ErrNoSuchWorkspace
	case ws.Missing:
		return ErrWorkspaceMissing
	case ws.Path != src.path:
		return agent.ErrHistoryWorkspace
	case a == nil:
		return ErrUnknownAgent
	case provider != src.provider:
		return fmt.Errorf("%w: the Agent was configured anew", agent.ErrHistoryInterrupted)
	}
	return nil
}

// mayBeOurs reports whether a native session may be the one a running turn of
// aibo began, whose ID the Agent has not told yet: importing it would bind it
// twice. w.mu is held.
func (w *Workbench) mayBeOurs(h *historyReading) bool {
	created := h.session.CreatedAt
	for _, s := range w.sessions {
		if s.running && s.info.Agent == h.source.choice.Agent && s.info.WorkspaceID == h.source.choice.WorkspaceID && s.info.NativeID() == "" &&
			// Sources may tell whole seconds only.
			(created.IsZero() || !created.Before(s.since.Add(-time.Second))) {
			return true
		}
	}
	return false
}

// importedHistory is a part of a timeline, or of what came after a boundary
// (HistoryTail), as the store takes it. It keeps the native numbers.
func importedHistory(messages []model.Message, markers []model.Marker, gaps []HistoryGapAt, summaries []HistorySummary) store.ImportedHistory {
	out := store.ImportedHistory{Messages: messages, Markers: markers}
	for _, g := range gaps {
		out.Gaps = append(out.Gaps, model.ImportGap(g))
	}
	for _, s := range summaries {
		out.Summaries = append(out.Summaries, model.ImportSummary(s))
	}
	return out
}

// whileOpen does work, which ends early when ctx is canceled or the workbench
// closes: closing waits for it. It reports false, without doing it, once the
// workbench is closing.
func (w *Workbench) whileOpen(ctx context.Context, work func(context.Context)) bool {
	w.mu.Lock()
	if w.closing {
		w.mu.Unlock()
		return false
	}
	w.pumps.Add(1)
	w.mu.Unlock()
	defer w.pumps.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-w.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	work(ctx)
	return true
}
