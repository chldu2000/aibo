package workbench

// LoseDraft deletes a draft reference from the database alone, so that
// delivering it fails.
func LoseDraft(w *Workbench, refID string) error { return w.st.DeleteDraft(refID) }

// MeasuredSizes is how many message sizes the workbench keeps for the
// session, and their sum: what the memory tracking costs (memory.go).
func MeasuredSizes(w *Workbench, id string) (sizes, content int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok {
		return 0, 0
	}
	return cap(s.sizes), int(s.content.content())
}
