package memprof

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
)

// The heap profile values the comparison reads: bytes still live at the
// snapshot, and bytes allocated since the process started.
const (
	InuseSpace = "inuse_space"
	AllocSpace = "alloc_space"
)

// Hotspot is one function's bytes in two snapshots: Delta = New - Base.
type Hotspot struct {
	Func  string `json:"func"`
	Base  int64  `json:"base"`
	New   int64  `json:"new"`
	Delta int64  `json:"delta"`
}

// MetricDiff compares one value of two snapshots: the totals, and the
// functions that changed most, by the size of the change.
type MetricDiff struct {
	Metric    string    `json:"metric"`
	BaseTotal int64     `json:"base_total"`
	NewTotal  int64     `json:"new_total"`
	Delta     int64     `json:"delta"`
	Top       []Hotspot `json:"top"`
}

// HeapDiff compares two heap snapshots, the later minus the earlier.
type HeapDiff struct {
	Base, New  string
	BaseMeta   *SnapshotMeta `json:",omitempty"`
	NewMeta    *SnapshotMeta `json:",omitempty"`
	Cumulative bool
	Period     int64
	Metrics    []MetricDiff
	Warnings   []string
}

// DiffProfiles compares base and new: by the function that allocated
// (flat), or by every function on the stack (cumulative), keeping the top
// functions by the size of their change.
func DiffProfiles(base, new *Profile, top int, cumulative bool) ([]MetricDiff, error) {
	var out []MetricDiff
	for _, metric := range []string{InuseSpace, AllocSpace} {
		bi, ni := base.TypeIndex(metric), new.TypeIndex(metric)
		if bi < 0 || ni < 0 {
			return nil, fmt.Errorf("%w: no %s values: not a heap profile", ErrBadProfile, metric)
		}
		b, bt := byFunction(base, bi, cumulative)
		n, nt := byFunction(new, ni, cumulative)
		d := MetricDiff{Metric: metric, BaseTotal: bt, NewTotal: nt, Delta: nt - bt}
		names := map[string]bool{}
		for f := range b {
			names[f] = true
		}
		for f := range n {
			names[f] = true
		}
		for f := range names {
			if h := (Hotspot{Func: f, Base: b[f], New: n[f], Delta: n[f] - b[f]}); h.Delta != 0 {
				d.Top = append(d.Top, h)
			}
		}
		sort.Slice(d.Top, func(i, j int) bool {
			ai, aj := abs(d.Top[i].Delta), abs(d.Top[j].Delta)
			if ai != aj {
				return ai > aj
			}
			return d.Top[i].Func < d.Top[j].Func
		})
		if top > 0 && len(d.Top) > top {
			d.Top = d.Top[:top]
		}
		out = append(out, d)
	}
	return out, nil
}

// byFunction sums a value by function, and in total.
func byFunction(p *Profile, idx int, cumulative bool) (map[string]int64, int64) {
	m := map[string]int64{}
	var total int64
	for _, s := range p.Samples {
		v := s.Values[idx]
		total += v
		stack := p.Stack(s)
		if len(stack) == 0 {
			continue
		}
		if !cumulative {
			m[stack[0]] += v
			continue
		}
		seen := map[string]bool{}
		for _, f := range stack {
			if !seen[f] {
				seen[f] = true
				m[f] += v
			}
		}
	}
	return m, total
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// DiffFiles compares two snapshot files, base the earlier: new - base.
// Warnings say what the numbers cannot tell, from the snapshots' .json.
func DiffFiles(basePath, newPath string, top int, cumulative bool) (*HeapDiff, error) {
	read := func(path string) (*Profile, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		p, err := ParseProfile(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (a damaged or partly written snapshot?)", filepath.Base(path), err)
		}
		return p, nil
	}
	bp, err := read(basePath)
	if err != nil {
		return nil, err
	}
	np, err := read(newPath)
	if err != nil {
		return nil, err
	}
	metrics, err := DiffProfiles(bp, np, top, cumulative)
	if err != nil {
		return nil, err
	}
	d := &HeapDiff{Base: basePath, New: newPath, Cumulative: cumulative, Period: np.Period, Metrics: metrics}
	if m, ok := ReadSnapshotMeta(basePath); ok {
		d.BaseMeta = &m
	}
	if m, ok := ReadSnapshotMeta(newPath); ok {
		d.NewMeta = &m
	}
	d.Warnings = diffWarnings(d, bp, np)
	return d, nil
}

func diffWarnings(d *HeapDiff, bp, np *Profile) []string {
	var w []string
	b, n := d.BaseMeta, d.NewMeta
	switch {
	case b == nil || n == nil:
		w = append(w, "A snapshot has no .json beside it: whether both come from one process, and whether a GC ran first, is unknown. "+
			"alloc_space counts from each process's start, so across processes its difference is not what was allocated in between.")
	case b.PID != n.PID || !b.ProcessStart.Equal(n.ProcessStart):
		w = append(w, fmt.Sprintf("The snapshots come from different processes (pid %d and %d): alloc_space counts from each one's start, "+
			"so its difference is not what was allocated in between; compare the in-use values only.", b.PID, n.PID))
	}
	if b != nil && n != nil && n.Time.Before(b.Time) {
		w = append(w, "The new snapshot is older than the base: the differences go backwards in time. Swap the arguments to read new - base.")
	} else if b == nil && n == nil && bp.TimeNanos > np.TimeNanos && np.TimeNanos != 0 {
		w = append(w, "The new profile is older than the base: the differences go backwards in time.")
	}
	if b != nil && n != nil {
		switch {
		case b.GC != n.GC:
			w = append(w, "Only one snapshot collected garbage first: their in-use values are not measured alike.")
		case !b.GC:
			w = append(w, "No GC ran before the snapshots: in-use values are as of the last collection, up to two cycles old.")
		default:
			w = append(w, "A GC ran before each snapshot: in-use values are current, but the collections freed memory and ran work the app would not have run then.")
		}
	}
	period := d.Period
	if period <= 0 {
		period = 512 * 1024
	}
	w = append(w, fmt.Sprintf("Heap profiles sample about one allocation every %s and scale it up: each value is an estimate, and a function's change of a few times that may be noise.", FormatBytes(period)))
	return w
}

// WriteText writes the comparison for a terminal.
func (d *HeapDiff) WriteText(out io.Writer) {
	fmt.Fprintf(out, "base: %s%s\nnew:  %s%s\n", d.Base, metaLine(d.BaseMeta), d.New, metaLine(d.NewMeta))
	mode := "flat (the function that allocated)"
	if d.Cumulative {
		mode = "cumulative (every function on the stack)"
	}
	fmt.Fprintf(out, "by function, %s; delta = new - base, negative when new has less\n", mode)
	for _, m := range d.Metrics {
		fmt.Fprintf(out, "\n%s  base %s  new %s  delta %s\n", m.Metric, FormatBytes(m.BaseTotal), FormatBytes(m.NewTotal), FormatSigned(m.Delta))
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(tw, "delta\tbase\tnew\t function")
		for _, h := range m.Top {
			fmt.Fprintf(tw, "%s\t%s\t%s\t %s\n", FormatSigned(h.Delta), FormatBytes(h.Base), FormatBytes(h.New), h.Func)
		}
		tw.Flush()
	}
	if len(d.Warnings) > 0 {
		fmt.Fprintln(out, "\nnotes:")
		for _, w := range d.Warnings {
			fmt.Fprintln(out, "- "+w)
		}
	}
}

func metaLine(m *SnapshotMeta) string {
	if m == nil {
		return " (no .json)"
	}
	gc := "no gc"
	if m.GC {
		gc = "gc first"
	}
	return fmt.Sprintf(" (%s, pid %d, %s, %s, %s/%s)", m.Time.Format("2006-01-02 15:04:05"), m.PID, gc, m.Build.Label(), m.Platform.OS, m.Platform.Arch)
}

// FormatBytes writes a byte count in binary units.
func FormatBytes(v int64) string {
	neg := v < 0
	f := float64(abs(v))
	unit := "B"
	for _, u := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if f < 1024 {
			break
		}
		f /= 1024
		unit = u
	}
	s := fmt.Sprintf("%.1f %s", f, unit)
	if unit == "B" {
		s = fmt.Sprintf("%d B", abs(v))
	}
	if neg {
		s = "-" + s
	}
	return s
}

// FormatSigned is FormatBytes with a sign on positive values too.
func FormatSigned(v int64) string {
	s := FormatBytes(v)
	if v > 0 {
		s = "+" + s
	}
	return strings.TrimSpace(s)
}
