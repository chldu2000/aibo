package workbench

import (
	"context"

	"github.com/chldu2000/aibo/internal/model"
)

// SnapshotHistory imports a native session as a read-only snapshot.
func SnapshotHistory(ctx context.Context, w *Workbench, p HistoryPick) (model.Session, error) {
	h, err := w.readHistory(ctx, p.WorkspaceID, p.Source.Agent, p.NativeID)
	if err != nil {
		return model.Session{}, err
	}
	return w.addImport(ctx, h, importAs{snapshot: true})
}
