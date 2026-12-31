package workbench

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

// Importing native sessions as previewed. Nothing is sent, and no native
// session started: the first message the user sends resumes it, as any
// session's, with the workbench's own mode and none of the source's rules.

var (
	// ErrHistoryStale: the native session is no longer as it was previewed.
	ErrHistoryStale = errors.New("the native session changed since the preview")
	// ErrImportedReadOnly: the session was imported to be read only, and
	// nothing can be sent in it.
	ErrImportedReadOnly = errors.New("the imported session can only be read")
)

// HistoryImportOutcome is what became of one native session to import.
type HistoryImportOutcome string

const (
	// HistoryNotTried: canceled before it was stored. Nothing is left of it.
	HistoryNotTried HistoryImportOutcome = ""
	HistoryImported HistoryImportOutcome = "imported"
	// HistoryExisting: a session has, or had, it already. It is unchanged.
	HistoryExisting HistoryImportOutcome = "existing"
	// HistoryOutdated: it is to be previewed again, and confirmed anew:
	// ErrHistoryStale, or ErrHistorySuspected for a session not shown before.
	HistoryOutdated HistoryImportOutcome = "outdated"
	// HistoryFailed: trying again, with the same pick, may do.
	HistoryFailed HistoryImportOutcome = "failed"
)

// HistoryImportResult is what became of a HistoryPick.
type HistoryImportResult struct {
	Pick    HistoryPick
	Outcome HistoryImportOutcome
	// SessionID is the session imported, or the existing one, which may be a
	// side conversation (model.Session.Temporary).
	SessionID string
	// Err is why it is outdated, or failed.
	Err error
}

// ImportHistory imports native sessions one after another, each whole or not
// at all, after checking again all that the previews told. It waits for the
// Agents: call it from a goroutine of its own. The results are in the order of
// picks. each, when not nil, is given every result as it is known, from the
// calling goroutine; it must not close the workbench.
//
// Canceling ctx, or closing the workbench, keeps what was imported. Picks can
// be given again: what was imported is then existing.
func (w *Workbench) ImportHistory(ctx context.Context, picks []HistoryPick, each func(i int, r HistoryImportResult)) []HistoryImportResult {
	out := make([]HistoryImportResult, len(picks))
	for i, p := range picks {
		out[i].Pick = p
	}
	w.whileOpen(ctx, func(ctx context.Context) {
		for i := range out {
			if ctx.Err() != nil {
				return
			}
			out[i] = w.importPick(ctx, picks[i])
			if each != nil {
				each(i, out[i])
			}
		}
	})
	return out
}

func (w *Workbench) importPick(ctx context.Context, p HistoryPick) HistoryImportResult {
	r := HistoryImportResult{Pick: p}
	x, err := w.importConfirmed(ctx, p)
	var managed *HistoryManagedError
	switch {
	case err == nil:
		r.Outcome, r.SessionID = HistoryImported, x.ID
	case errors.As(err, &managed):
		r.Outcome, r.SessionID = HistoryExisting, managed.SessionID
	case ctx.Err() != nil:
		r.Outcome = HistoryNotTried
	case errors.Is(err, ErrHistoryStale), errors.Is(err, ErrHistorySuspected):
		r.Outcome, r.Err = HistoryOutdated, err
	default:
		r.Outcome, r.Err = HistoryFailed, err
	}
	if r.Err != nil {
		w.log.Warn("native session not imported", "agent", string(p.Source.Agent), "outcome", string(r.Outcome), "error", r.Err.Error())
	}
	return r
}

// importConfirmed imports a native session if it still is as confirmed.
func (w *Workbench) importConfirmed(ctx context.Context, p HistoryPick) (model.Session, error) {
	// Before reading it, which may take long.
	if _, err := w.unmanaged(p.Source, p.NativeID); err != nil {
		return model.Session{}, err
	}
	h, err := w.readHistory(ctx, p.WorkspaceID, p.Source.Agent, p.NativeID)
	switch {
	case err != nil:
		return model.Session{}, err
	case h.session.Activity == agent.HistoryRunning:
		return model.Session{}, ErrHistoryRunning
	case h.timeline.Boundary != p.Boundary || h.session.Source != p.Source:
		// The version alone may differ for the same content.
		return model.Session{}, ErrHistoryStale
	}
	return w.addImport(ctx, h, importAs{suspected: p.Suspected})
}

// importAs is how a reading is stored as a session.
type importAs struct {
	// suspected are the sessions the user said it is not the same as.
	suspected []string
	// snapshot makes it a read-only copy, not bound to the native session,
	// which another session may have.
	snapshot bool
}

// addImport stores a reading as a new session, whole or not at all, unless ctx
// was canceled or what it was read from changed. Holding w.mu throughout, no
// session of the workbench can take the native session meanwhile; the store
// sees to other processes. It returns a *HistoryManagedError when a session
// has the native session.
func (w *Workbench) addImport(ctx context.Context, h *historyReading, as importAs) (model.Session, error) {
	x, err := w.storeImport(ctx, h, as)
	if err != nil {
		return model.Session{}, err
	}
	w.log.Info("native session imported", "session", x.ID, "agent", string(x.Agent), "read_only", x.ReadOnly, "snapshot", as.snapshot, "history", h.timeline)
	w.notify(Change{SessionID: x.ID})
	return x, nil
}

func (w *Workbench) storeImport(ctx context.Context, h *historyReading, as importAs) (model.Session, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return model.Session{}, err
	}
	if err := w.historyHolds(h.source); err != nil {
		return model.Session{}, err
	}
	if !as.snapshot {
		suspected, err := w.unmanaged(h.session.Source, h.session.ID)
		if err != nil {
			return model.Session{}, err
		}
		if slices.ContainsFunc(suspected, func(id string) bool { return !slices.Contains(as.suspected, id) }) {
			return model.Session{}, ErrHistorySuspected
		}
		if w.mayBeOurs(h) {
			return model.Session{}, ErrHistoryRunning
		}
	}
	x := h.newSession(w.now(), as.snapshot)
	x.Mode = w.settings.DefaultModes[x.Agent]
	t := h.timeline
	if err := w.st.ImportSession(store.NewImport{Session: x, History: importedHistory(t.Messages, t.Markers, t.Gaps, t.Summaries),
		Boundary: string(t.Boundary), Version: h.version, Snapshot: as.snapshot}); err != nil {
		return model.Session{}, err
	}
	if !as.snapshot {
		x.NativeIDs = []string{h.session.ID}
	}
	w.sessions[x.ID] = &session{info: x}
	return x, nil
}

// newSession is the session a reading becomes, imported at now. Of the source
// it takes the title and the times, and no setting.
func (h *historyReading) newSession(now time.Time, snapshot bool) model.Session {
	s, title := h.session, defaultTitle(h.session.Title)
	created, active := s.CreatedAt, s.ActiveAt
	var last time.Time
	for _, m := range h.timeline.Messages {
		if title == "" && m.Kind == model.UserMessage {
			title = defaultTitle(m.Text)
		}
		if m.CreatedAt.IsZero() {
			continue
		}
		if last = m.CreatedAt; created.IsZero() {
			created = m.CreatedAt
		}
	}
	if active.IsZero() {
		active = last
	}
	if active.IsZero() {
		active = now
	}
	if created.IsZero() {
		created = active
	}
	return model.Session{ID: newID("s_"), WorkspaceID: h.source.choice.WorkspaceID, Agent: h.source.choice.Agent, Title: title,
		CreatedAt: created, ActiveAt: active, ReadOnly: snapshot || !h.support.Resume,
		Import: &model.Import{Source: s.Source, NativeID: s.ID, At: now, Title: s.Title, CreatedAt: s.CreatedAt, ActiveAt: s.ActiveAt}}
}

// ImportNotes tells what is known of a session's imported messages besides the
// messages themselves: which import brought which, and what is missing. They
// are empty for a session that was not imported.
func (w *Workbench) ImportNotes(id string) (model.ImportNotes, error) {
	w.mu.Lock()
	_, ok := w.sessions[id]
	w.mu.Unlock()
	if !ok {
		return model.ImportNotes{}, ErrNoSuchSession
	}
	return w.st.ImportNotes(id)
}

// importedReadOnly reports whether nothing may be sent in the session, nor a
// native session started for it. The ReadOnly of a side conversation is
// another matter: it is sent to, and its Agent held to reading.
func importedReadOnly(x model.Session) bool { return x.Import != nil && x.ReadOnly }
