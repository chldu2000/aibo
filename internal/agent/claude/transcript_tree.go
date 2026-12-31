package claude

import "slices"

// A record is a tree that only grows: going back in a conversation leaves the
// other branch in the file. The current one leads to the last message. Two
// things do not lie on the way there: of calls made in parallel, all results
// but one, and the messages a compaction kept. testdata/history has samples,
// with what the official SDK makes of them. Where that goes on with a part of
// the conversation, aibo refuses to.

// conversation is the entries of the current branch, oldest first.
func (t *transcript) conversation() ([]int, error) {
	chain, err := t.up(t.leaf, -1)
	if err != nil {
		return nil, err
	}
	if chain, err = t.withKept(chain); err != nil {
		return nil, err
	}
	order, err := t.withParallel(chain)
	if err != nil {
		return nil, err
	}
	return order, t.paired(order)
}

// up follows the parents of from to until, or with -1 to where the chain
// starts, and returns them oldest first.
func (t *transcript) up(from, until int) ([]int, error) {
	seen := map[int]bool{}
	var out []int
	for i := from; ; {
		e := &t.entries[i]
		if seen[i] {
			return nil, unreliable("the messages run in a circle")
		}
		if e.side {
			return nil, unreliable("the conversation runs through a subagent's")
		}
		seen[i] = true
		out = append(out, i)
		if i == until {
			break
		}
		if e.parent == "" {
			if until >= 0 {
				return nil, unreliable("the messages a compaction kept do not hang together")
			}
			break
		}
		p, ok := t.byID[e.parent]
		if !ok {
			return nil, unreliable("a message before is missing")
		}
		i = p
	}
	slices.Reverse(out)
	return out, nil
}

// withKept puts the messages compactions kept back after their anchors.
func (t *transcript) withKept(chain []int) ([]int, error) {
	for _, b := range slices.Clone(chain) {
		e := &t.entries[b]
		if e.strange {
			return nil, unreliable("a compaction kept messages in an unknown way")
		}
		if e.segment == nil {
			continue
		}
		head, okHead := t.byID[e.segment.Head]
		anchor, okAnchor := t.byID[e.segment.Anchor]
		tail, okTail := t.byID[e.segment.Tail]
		at := slices.Index(chain, anchor)
		if !okHead || !okAnchor || !okTail || at < slices.Index(chain, b) {
			return nil, unreliable("the messages a compaction kept are missing")
		}
		kept, err := t.up(tail, head)
		if err != nil {
			return nil, err
		}
		on := map[int]bool{}
		for _, i := range chain {
			on[i] = true
		}
		if slices.ContainsFunc(kept, func(i int) bool { return on[i] }) {
			return nil, unreliable("the messages a compaction kept come twice")
		}
		chain = slices.Insert(chain, at+1, kept...)
	}
	return chain, nil
}

// weave is a branch into which the entries of parallel calls are put back. The
// lines of one API message are a group, with the results of its calls.
type weave struct {
	t *transcript
	// next[i+1] is the entry after i, next[0] the first; -1 ends.
	next []int
	in   []bool
	// group is the group each entry on the branch belongs to, if any.
	group []string
	// follows are the entries a group's own messages come after.
	follows map[string]map[int]bool
	// calls are those made with each ID, which may be used again once the call
	// before has its result.
	calls map[string][]transcriptCall
	// first is the call the first result of each entry is of.
	first []transcriptCall
	// answered has the calls with a result: true when the chain led there.
	answered map[answeredCall]bool
}

// transcriptCall is where a call was made: which entry, which of its calls.
type transcriptCall struct {
	group    string
	entry, n int // entry is noCall for a call that is not on the branch
}

const noCall = -1

func (c transcriptCall) before(d transcriptCall) bool {
	return c.entry < d.entry || c.entry == d.entry && c.n < d.n
}

// answeredCall tells calls with the same ID apart by their entry.
type answeredCall struct {
	entry int
	id    string
}

// call is the last call noted with an ID that is one of those asked for.
func (w *weave) call(id string, ok func(transcriptCall) bool) transcriptCall {
	for _, c := range slices.Backward(w.calls[id]) {
		if ok(c) {
			return c
		}
	}
	return transcriptCall{entry: noCall}
}

// chainCalls are the calls the results of the chain's entry i are of, while
// only what comes before it has joined.
func (w *weave) chainCalls(i int) []transcriptCall {
	e := &w.t.entries[i]
	var of []transcriptCall
	for _, id := range e.results {
		of = append(of, w.call(id, func(c transcriptCall) bool {
			return e.source == "" || w.t.entries[c.entry].uuid == e.source
		}))
	}
	return of
}

// join notes that entry i is on the branch. of are the calls its results are of.
func (w *weave) join(i int, of []transcriptCall, chain bool) {
	e := &w.t.entries[i]
	w.in[i] = true
	switch {
	case e.kind == "assistant":
		g := e.messageID
		if g == "" {
			g = e.uuid
		}
		w.group[i] = g
		if w.follows[g] == nil {
			w.follows[g] = map[int]bool{}
		}
		w.follows[g][w.t.owner(i)] = true
		for n, id := range e.calls {
			w.calls[id] = append(w.calls[id], transcriptCall{group: g, entry: i, n: n})
		}
	case len(e.results) > 0:
		w.first[i], w.group[i] = of[0], of[0].group
		for k, id := range e.results {
			w.answered[answeredCall{of[k].entry, id}] = chain
		}
	}
}

// insert puts entry i after the entry start (-1 for the front) and those that
// pass after it. Entries that are neither messages nor boundaries always do.
func (w *weave) insert(i, start int, of []transcriptCall, pass func(j int) bool) {
	at := start
	for j := w.next[at+1]; j >= 0; j = w.next[at+1] {
		if e := &w.t.entries[j]; (e.isMessage() || e.boundary) && !pass(j) {
			break
		}
		at = j
	}
	w.next[i+1], w.next[at+1] = w.next[at+1], i
	w.join(i, of, false)
}

// Results of owner that are no entry.
const (
	ownerNone    = -1 // it comes first
	ownerMissing = -2
)

// owner is the message or boundary an entry comes after, past what else
// stands between.
func (t *transcript) owner(i int) int {
	for range t.entries {
		if t.entries[i].parent == "" {
			return ownerNone
		}
		p, ok := t.byID[t.entries[i].parent]
		if !ok {
			return ownerMissing
		}
		if e := &t.entries[p]; e.isMessage() || e.boundary {
			return p
		}
		i = p
	}
	return ownerMissing
}

// withParallel puts back what belongs to the chain's groups and does not lie
// on it: more lines of the message, and more results. What the chain has stays
// in its order.
//
// Results go in the order of their calls. The samples agree with that, but
// would also with putting those off the chain first. Of the two, only this one
// keeps the order when the conversation goes on from another result.
func (t *transcript) withParallel(chain []int) ([]int, error) {
	n := len(t.entries)
	w := &weave{t: t, next: make([]int, n+1), in: make([]bool, n), group: make([]string, n),
		follows: map[string]map[int]bool{}, calls: map[string][]transcriptCall{}, first: make([]transcriptCall, n),
		answered: map[answeredCall]bool{}}
	last := -1
	for _, i := range chain {
		w.next[last+1] = i
		w.join(i, w.chainCalls(i), true)
		last = i
	}
	w.next[last+1] = -1
	// In the file, whatever an entry comes after stands before it.
	for i := range t.entries {
		e := &t.entries[i]
		if w.in[i] || e.side {
			continue
		}
		switch {
		case e.kind == "assistant":
			w.addMessage(i)
		case e.kind == "user" && len(e.results) > 0:
			if err := w.addResults(i); err != nil {
				return nil, err
			}
		}
	}
	order := make([]int, 0, len(chain))
	for i := w.next[0]; i >= 0; i = w.next[i+1] {
		order = append(order, i)
	}
	return order, nil
}

// addMessage puts back a line of a message the branch has others of, unless it
// is of another branch.
func (w *weave) addMessage(i int) {
	g := w.t.entries[i].messageID
	if g == "" || w.follows[g] == nil {
		return
	}
	o := w.t.owner(i)
	if o == ownerMissing || o >= 0 && !w.in[o] {
		return
	}
	if !w.follows[g][o] && (o < 0 || w.group[o] != g) {
		return
	}
	w.insert(i, o, nil, func(j int) bool { return w.group[j] == g && j < i })
}

// addResults puts back results of calls on the branch. One that may be of such
// a call, but does not say so consistently, is an error.
func (w *weave) addResults(i int) error {
	e := &w.t.entries[i]
	from := w.t.owner(i)
	if e.source != "" {
		s, ok := w.t.byID[e.source]
		if !ok || slices.ContainsFunc(e.results, func(id string) bool { return !slices.Contains(w.t.entries[s].calls, id) }) {
			if ok && w.in[s] || slices.ContainsFunc(e.results, func(id string) bool { return len(w.calls[id]) > 0 }) {
				return unreliable("a tool result names a message that did not make its call")
			}
			return nil // another branch's
		}
		from = s
	}
	if from < 0 || !w.in[from] || w.t.entries[from].kind != "assistant" {
		return nil // another branch's
	}
	g, had, again := w.group[from], 0, false
	var of []transcriptCall
	for _, id := range e.results {
		c := w.call(id, func(c transcriptCall) bool {
			return c.entry == from || e.source == "" && c.group == g
		})
		if c.entry == noCall {
			return unreliable("a tool result has no call of its own")
		}
		of = append(of, c)
		onChain, ok := w.answered[answeredCall{c.entry, id}]
		if !ok { // the chain may have the result, but not the call
			onChain, ok = w.answered[answeredCall{noCall, id}]
		}
		if ok {
			had++
			again = again || !onChain
		}
	}
	if had > 0 {
		if had == len(e.results) && !again {
			return nil // the chain has the one that counts
		}
		return unreliable("a tool call has two results")
	}
	w.insert(i, from, of, func(j int) bool {
		return w.group[j] == g && (w.t.entries[j].kind == "assistant" || w.first[j].before(of[0]))
	})
	return nil
}

// paired verifies that each result comes after its call, is its only one, and
// names no other message as the one that made it. Older records name none. An
// ID is only used again after the result: before, whose that is would be a
// guess.
func (t *transcript) paired(order []int) error {
	open := map[string]int{} // the entries that made the calls
	for _, i := range order {
		e := &t.entries[i]
		for _, id := range e.calls {
			if _, ok := open[id]; ok {
				return unreliable("two calls without a result have one ID")
			}
			open[id] = i
		}
		for _, id := range e.results {
			from, ok := open[id]
			if !ok {
				return unreliable("a tool result has no call of its own")
			}
			if e.source != "" && t.entries[from].uuid != e.source {
				return unreliable("a tool result names a message that did not make its call")
			}
			delete(open, id)
		}
	}
	return nil
}
