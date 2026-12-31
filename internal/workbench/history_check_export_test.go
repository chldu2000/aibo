package workbench

import "github.com/chldu2000/aibo/internal/model"

// HistoryMark is up to where a session is known to hold its native history.
func HistoryMark(w *Workbench, id string) (model.HistoryMark, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.st.HistoryMark(id)
}
