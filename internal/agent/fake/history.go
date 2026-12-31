package fake

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/chldu2000/aibo/internal/agent"
)

// History scripts the native sessions the fake did not start
// (agent.HistoryProvider). They are handed out as scripted, without
// comparing workspaces, so that tests can offer the workbench wrong ones.
type History struct {
	Support agent.HistorySupport
	// SupportErr fails telling Support, as an Agent signed out does.
	SupportErr error
	// Pages are the list's, in order; the fake makes their cursors. Archived
	// sessions are left out unless the query includes them.
	Pages []HistoryPage
	// Reads are the native sessions that can be read, by ID.
	Reads map[string]HistoryRead
}

// HistoryPage is a page of the list, or, with Err, how asking for it fails.
type HistoryPage struct {
	Sessions []agent.HistorySession
	Err      error
}

// HistoryRead is how reading a native session goes: Batches in order, then
// Err, or else Result.
type HistoryRead struct {
	Batches [][]agent.HistoryItem
	Err     error
	Result  agent.HistoryResult
}

// history is what the fake does with histories, under its mu.
type history struct {
	script History
	held   chan struct{} // lists and batches wait for it to close
	open   int
	lists  []agent.HistoryQuery
	reads  []agent.HistoryRef
}

// SetHistory sets the native sessions to find and read; at first the fake
// supports none of it. The caller leaves h alone from then on.
func (a *Agent) SetHistory(h History) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history.script = h
}

// HoldHistory makes every page, and every batch and end of a reading, wait
// until release, called once, or until its context ends.
func (a *Agent) HoldHistory() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	a.history.held = ch
	return func() {
		a.mu.Lock()
		if a.history.held == ch {
			a.history.held = nil
		}
		a.mu.Unlock()
		close(ch)
	}
}

// OpenHistories counts the lists and readings under way, each of which
// stands for a process or a connection of an adapter's.
func (a *Agent) OpenHistories() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.history.open
}

// HistoryLists returns the queries of every ListHistory so far, in order.
func (a *Agent) HistoryLists() []agent.HistoryQuery {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.history.lists)
}

// HistoryReads returns what every ReadHistory so far was asked for, in order.
func (a *Agent) HistoryReads() []agent.HistoryRef {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.history.reads)
}

func (a *Agent) HistorySupport(ctx context.Context, _ string) (agent.HistorySupport, error) {
	if err := ctx.Err(); err != nil {
		return agent.HistorySupport{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.history.script.SupportErr; err != nil {
		return agent.HistorySupport{}, err
	}
	return a.history.script.Support, nil
}

func (a *Agent) ListHistory(ctx context.Context, q agent.HistoryQuery) (agent.HistoryPage, error) {
	a.mu.Lock()
	a.history.lists = append(a.history.lists, q)
	script := a.history.script
	a.mu.Unlock()
	if !script.Support.List || q.Archived && !script.Support.Archived {
		return agent.HistoryPage{}, agent.ErrHistoryUnsupported
	}
	defer a.openHistory()()
	if err := a.awaitHistory(ctx); err != nil {
		return agent.HistoryPage{}, err
	}
	n := 0
	if q.Cursor != "" {
		var err error
		if n, err = strconv.Atoi(string(q.Cursor)); err != nil || n < 1 || n >= len(script.Pages) {
			return agent.HistoryPage{}, fmt.Errorf("%w: unknown cursor", agent.ErrHistoryInterrupted)
		}
	}
	if n >= len(script.Pages) {
		return agent.HistoryPage{}, nil
	}
	if err := script.Pages[n].Err; err != nil {
		return agent.HistoryPage{}, err
	}
	var page agent.HistoryPage
	for _, s := range script.Pages[n].Sessions {
		if q.Archived || !s.Archived {
			page.Sessions = append(page.Sessions, s)
		}
	}
	if n+1 < len(script.Pages) {
		page.Next = agent.HistoryCursor(strconv.Itoa(n + 1))
	}
	return page, nil
}

func (a *Agent) ReadHistory(ctx context.Context, ref agent.HistoryRef, yield func([]agent.HistoryItem) error) (agent.HistoryResult, error) {
	a.mu.Lock()
	a.history.reads = append(a.history.reads, ref)
	script := a.history.script
	a.mu.Unlock()
	if !script.Support.Read {
		return agent.HistoryResult{}, agent.ErrHistoryUnsupported
	}
	read, ok := script.Reads[ref.ID]
	if !ok {
		return agent.HistoryResult{}, agent.ErrHistoryNotFound
	}
	defer a.openHistory()()
	for _, batch := range read.Batches {
		if err := a.awaitHistory(ctx); err != nil {
			return agent.HistoryResult{}, err
		}
		if err := yield(cloneItems(batch)); err != nil {
			return agent.HistoryResult{}, err
		}
	}
	if err := a.awaitHistory(ctx); err != nil {
		return agent.HistoryResult{}, err
	}
	if read.Err != nil {
		return agent.HistoryResult{}, read.Err
	}
	// A HistoryResult holds only values: returning it copies it whole.
	return read.Result, nil
}

// cloneItems copies items and all they point to, so that a reader may change
// its batch while others read the same script.
func cloneItems(items []agent.HistoryItem) []agent.HistoryItem {
	items = slices.Clone(items)
	for i := range items {
		it := &items[i]
		it.Attachments = slices.Clone(it.Attachments)
		it.Plan = slices.Clone(it.Plan)
		if it.Call != nil {
			call := *it.Call
			call.Input = slices.Clone(call.Input)
			call.Changes = slices.Clone(call.Changes)
			it.Call = &call
		}
		if it.Result != nil {
			result := *it.Result
			if result.ExitCode != nil {
				code := *result.ExitCode
				result.ExitCode = &code
			}
			result.Changes = slices.Clone(result.Changes)
			it.Result = &result
		}
		if it.Gap != nil {
			gap := *it.Gap
			it.Gap = &gap
		}
	}
	return items
}

// openHistory counts a list or a reading as under way until done.
func (a *Agent) openHistory() (done func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history.open++
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.history.open--
	}
}

// awaitHistory waits while histories are held, and returns ctx's error once
// it ended.
func (a *Agent) awaitHistory(ctx context.Context) error {
	a.mu.Lock()
	held := a.history.held
	a.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}
