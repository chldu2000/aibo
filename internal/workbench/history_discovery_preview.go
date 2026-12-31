package workbench

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// previewEnds is how many messages a preview shows of either end.
const previewEnds = 5

// HistoryPreviewState is how looking at a native session goes.
type HistoryPreviewState struct {
	// ID is what was asked for, empty when no session is looked at.
	ID      string
	Loading bool
	// Err is why it cannot be previewed, nor imported: a *HistoryManagedError
	// when a session has it.
	Err error
	// Result is set once it was read whole.
	Result *HistoryPreview
}

// HistoryPreview is a native session as it was read. Nothing of it is stored,
// and it is not to be changed.
type HistoryPreview struct {
	WorkspaceID string
	// Session has the ID as its source writes it. Its Activity tells whether
	// it is running, when it can be previewed but not imported.
	Session agent.HistorySession
	// Support tells with Resume whether the session could be continued.
	Support agent.HistorySupport
	// Version and Boundary tell, on a later reading, whether this is still
	// what is there.
	Version  agent.HistoryVersion
	Boundary HistoryBoundary
	// Head and Tail are the first and the last messages of all Total. A short
	// history is all in Head.
	Head, Tail []model.Message
	Total      int
	// Markers, Gaps and Summaries are the whole history's.
	Markers   []model.Marker
	Gaps      []HistoryGapAt
	Summaries []HistorySummary
	// Suspected are the sessions that may have it (model.NativeMatches).
	Suspected []string
}

// HistoryPick is a previewed native session the user wants imported.
type HistoryPick struct {
	WorkspaceID string
	Source      agent.HistorySource
	NativeID    string
	Version     agent.HistoryVersion
	Boundary    HistoryBoundary
	// Suspected are the sessions the user said it is not the same as.
	Suspected []string
}

// Confirm picks the session as previewed. It returns ErrHistoryRunning, or
// ErrHistorySuspected unless distinct says that the user was shown Suspected
// and wants to go on. It stores nothing: whoever imports checks it again.
func (p *HistoryPreview) Confirm(distinct bool) (HistoryPick, error) {
	if p.Session.Activity == agent.HistoryRunning {
		return HistoryPick{}, ErrHistoryRunning
	}
	if len(p.Suspected) > 0 && !distinct {
		return HistoryPick{}, ErrHistorySuspected
	}
	return HistoryPick{WorkspaceID: p.WorkspaceID, Source: p.Session.Source, NativeID: p.Session.ID,
		Version: p.Version, Boundary: p.Boundary, Suspected: slices.Clone(p.Suspected)}, nil
}

// Preview reads a native session of the source selected, a candidate or one
// whose ID the user typed, leaving the preview before. It does nothing before
// the source is known to read sessions (HistoryState.Support).
func (d *HistoryDiscovery) Preview(id string) {
	id = strings.TrimSpace(id)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.source == nil || !d.state.Support.Read {
		return
	}
	d.leavePreview()
	if !nativeIDForm(id) {
		d.state.Preview = HistoryPreviewState{ID: id, Err: ErrNativeIDForm}
		return
	}
	src, support := d.source, d.state.Support
	ctx, cancel := context.WithCancel(src.ctx)
	d.cancelPreview = cancel
	d.state.Preview = HistoryPreviewState{ID: id, Loading: true}
	go func() {
		defer cancel()
		d.run(ctx, func(ctx context.Context) {
			p, err := d.w.previewHistory(ctx, src, support, id)
			d.update(ctx, func(st *HistoryState) { st.Preview = HistoryPreviewState{ID: id, Err: err, Result: p} })
		})
	}()
}

// ClosePreview leaves the preview, and stops its reading.
func (d *HistoryDiscovery) ClosePreview() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leavePreview()
}

// leavePreview is ClosePreview with d.mu held.
func (d *HistoryDiscovery) leavePreview() {
	if d.cancelPreview != nil {
		d.cancelPreview()
	}
	d.cancelPreview, d.state.Preview = nil, HistoryPreviewState{}
}

// previewHistory reads a native session whole, and checks by the workbench's
// own rules that it is the one asked for, of the workspace, and not managed.
func (w *Workbench) previewHistory(ctx context.Context, src *historySource, support agent.HistorySupport, id string) (*HistoryPreview, error) {
	// Before reading it, which may take long.
	if _, err := w.unmanaged(agent.HistorySource{Agent: src.choice.Agent}, id); err != nil {
		return nil, err
	}
	var n HistoryNormalizer
	res, err := src.provider.ReadHistory(ctx, agent.HistoryRef{ID: id, Workspace: src.path}, n.Add)
	if err != nil {
		return nil, err
	}
	s := res.Session
	switch {
	case !nativeIDForm(s.ID) || !strings.EqualFold(s.ID, id):
		// An Agent may write an ID's letters otherwise than the user did.
		return nil, fmt.Errorf("%w: another session was read", agent.ErrHistoryUnreliable)
	case s.Source.Agent != src.choice.Agent:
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
	// Again, by the ID and the store its source tells, and as of now.
	suspected, err := w.unmanaged(s.Source, s.ID)
	if err != nil {
		return nil, err
	}
	p := &HistoryPreview{WorkspaceID: src.choice.WorkspaceID, Session: s, Support: support, Version: res.Version, Boundary: t.Boundary,
		Total: len(t.Messages), Markers: t.Markers, Gaps: t.Gaps, Summaries: t.Summaries, Suspected: suspected}
	// Cloned, or they would keep the whole history in memory.
	if p.Total <= 2*previewEnds {
		p.Head = slices.Clone(t.Messages)
	} else {
		p.Head, p.Tail = slices.Clone(t.Messages[:previewEnds]), slices.Clone(t.Messages[p.Total-previewEnds:])
	}
	return p, nil
}

// unmanaged returns the sessions that may have a native session, or a
// *HistoryManagedError when one certainly has. No Agent is known to share
// another's store yet: a session aibo began with one is at most suspected.
func (w *Workbench) unmanaged(source agent.HistorySource, id string) ([]string, error) {
	found, err := w.st.FindNative(model.NativeRef{Source: source, ID: id})
	if err != nil {
		return nil, err
	}
	if found.Bound != "" {
		return nil, &HistoryManagedError{SessionID: found.Bound}
	}
	return found.Suspected, nil
}
