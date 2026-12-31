package workbench

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
)

// Why a history does not go on from a boundary (HistoryTimeline.Since).
var (
	// ErrHistoryRewritten: what came before the boundary is not the same.
	ErrHistoryRewritten = errors.New("the native history changed before the boundary")
	// ErrHistoryShortened: the history ends before the boundary.
	ErrHistoryShortened = errors.New("the native history ends before the boundary")
	// ErrHistoryRules: the boundary was made by other rules, or is none, and
	// nothing can be said of it.
	ErrHistoryRules = errors.New("the boundary cannot be compared by the present rules")
)

// historyRules is the version of digestHistoryItem. Boundaries are stored:
// any change to what a digest covers, or how, needs another version.
const historyRules = 1

// HistoryBoundary is a place in a native session's history: how many items
// came before it, and a digest of them all. It holds no content, and is
// stored as it is. It says nothing of which native session it is of.
type HistoryBoundary string

type historyDigest [sha256.Size]byte

// historyPoint is the state after an item: the digest up to it, the message
// the item went into (0: none), and how much of the timeline there was.
type historyPoint struct {
	digest                             historyDigest
	seq                                int
	messages, markers, gaps, summaries int
}

func boundaryOf(points []historyPoint) HistoryBoundary {
	return HistoryBoundary(fmt.Sprintf("%d:%d:%x", historyRules, len(points), points[len(points)-1].digest))
}

func (b HistoryBoundary) parse() (items int, digest historyDigest, err error) {
	parts := strings.Split(string(b), ":")
	if len(parts) != 3 || parts[0] != strconv.Itoa(historyRules) {
		return 0, digest, ErrHistoryRules
	}
	items, err = strconv.Atoi(parts[1])
	sum, hexErr := hex.DecodeString(parts[2])
	if err != nil || items < 1 || hexErr != nil || len(sum) != len(digest) {
		return 0, digest, ErrHistoryRules
	}
	copy(digest[:], sum)
	return items, digest, nil
}

// HistoryTail is what a history has after a boundary, numbered as in its
// HistoryTimeline.
type HistoryTail struct {
	// Messages are the new ones.
	Messages []model.Message
	// Updated are messages from before the boundary, as they are now, to
	// which something came after it: a tool call's result, or a subagent's
	// message.
	Updated   []model.Message
	Markers   []model.Marker
	Gaps      []HistoryGapAt
	Summaries []HistorySummary
	// Boundary is the timeline's: the same as asked with when nothing is new.
	Boundary HistoryBoundary
}

// Since is what came after b, a boundary of an earlier reading of the same
// native session. An error means that the earlier history is not known to be
// the start of this one: nothing can be appended.
func (t HistoryTimeline) Since(b HistoryBoundary) (HistoryTail, error) {
	items, digest, err := b.parse()
	if err != nil {
		return HistoryTail{}, err
	}
	if items > len(t.points) {
		return HistoryTail{}, ErrHistoryShortened
	}
	at := t.points[items-1]
	if at.digest != digest {
		return HistoryTail{}, ErrHistoryRewritten
	}
	tail := HistoryTail{Messages: t.Messages[at.messages:], Markers: t.Markers[at.markers:], Gaps: t.Gaps[at.gaps:],
		Summaries: t.Summaries[at.summaries:], Boundary: t.Boundary}
	updated := map[int]bool{}
	for _, p := range t.points[items:] {
		if p.seq > 0 && p.seq <= at.messages {
			updated[p.seq] = true
		}
	}
	for _, seq := range slices.Sorted(maps.Keys(updated)) {
		tail.Updated = append(tail.Updated, t.Messages[seq-1])
	}
	return tail, nil
}

// digestHistoryItem is the digest of a history up to it, given the one
// before. It covers the kind, what was written, the ID where it is stable,
// and which call an item belongs to: parent is the number of the subagent's
// call, about that of the call it is or is the result of.
//
// Left out is what may differ between readings of the same conversation: the
// times, the turns' IDs, IDs not known to be stable, and tools' IDs, for
// which the numbers of the calls stand.
func digestHistoryItem(before historyDigest, it agent.HistoryItem, parent, about int) historyDigest {
	d := historyHash{sha256.New()}
	d.Write(before[:])
	d.text(string(it.Kind))
	if it.StableID {
		d.text(it.NativeID)
	} else {
		d.text("")
	}
	d.number(parent)
	d.number(about)
	d.text(it.Text)
	d.text(it.Thinking)
	d.flag(it.CommandOutput)
	d.number(len(it.Attachments))
	for _, a := range it.Attachments {
		d.text(a.Name)
		d.text(a.MIME)
	}
	d.number(len(it.Plan))
	for _, p := range it.Plan {
		d.text(p.Text)
		d.text(string(p.Status))
	}
	if c := it.Call; c != nil {
		d.text(c.Name)
		d.input(c.Input)
		d.changes(c.Changes)
	}
	if r := it.Result; r != nil {
		d.text(r.Output)
		d.flag(r.IsError)
		d.flag(r.Declined)
		d.flag(r.ExitCode != nil)
		if r.ExitCode != nil {
			d.number(*r.ExitCode)
		}
		d.changes(r.Changes)
	}
	if g := it.Gap; g != nil {
		d.text(string(g.Kind))
		d.text(g.Native)
	}
	var sum historyDigest
	d.Sum(sum[:0])
	return sum
}

// historyHash writes values so that no two sequences of them look the same:
// texts go after their length.
type historyHash struct{ hash.Hash }

func (d historyHash) number(n int) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	d.Write(b[:])
}

func (d historyHash) text(s string) {
	d.number(len(s))
	io.WriteString(d.Hash, s)
}

func (d historyHash) flag(on bool) {
	if on {
		d.number(1)
	} else {
		d.number(0)
	}
}

func (d historyHash) changes(cs []agent.FileChange) {
	d.number(len(cs))
	for _, c := range cs {
		d.text(c.Path)
		d.text(string(c.Kind))
		d.text(c.MovedTo)
		d.text(c.Patch)
	}
}

// input writes a call's input by its meaning: neither its spacing, nor the
// order of its fields, nor fields that hold nothing.
func (d historyHash) input(raw json.RawMessage) {
	raw = historyInput(raw)
	if raw == nil {
		d.json(nil)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // as written: large ones would lose digits
	var v any
	if err := dec.Decode(&v); err != nil {
		d.text(string(raw))
		return
	}
	if v = withoutEmpty(v); holdsNothing(v) {
		v = nil
	}
	d.json(v)
}

// json writes a decoded value itself, not as encoding/json would: digests
// are stored, and outlive a change of its escaping.
func (d historyHash) json(v any) {
	switch v := v.(type) {
	case nil:
		d.text("null")
	case bool:
		d.text("bool")
		d.flag(v)
	case json.Number:
		d.text("number")
		d.text(v.String())
	case string:
		d.text("string")
		d.text(v)
	case []any:
		d.text("array")
		d.number(len(v))
		for _, e := range v {
			d.json(e)
		}
	case map[string]any:
		d.text("object")
		d.number(len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			d.text(k)
			d.json(v[k])
		}
	}
}

// withoutEmpty drops the fields that are null, {} or [], which a source may
// as well leave out. "", 0 and false say something, and an array's elements
// keep their places.
func withoutEmpty(v any) any {
	switch v := v.(type) {
	case []any:
		for i, e := range v {
			v[i] = withoutEmpty(e)
		}
	case map[string]any:
		for k, e := range v {
			if e = withoutEmpty(e); holdsNothing(e) {
				delete(v, k)
			} else {
				v[k] = e
			}
		}
	}
	return v
}

func holdsNothing(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}
