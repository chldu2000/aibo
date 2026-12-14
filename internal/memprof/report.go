package memprof

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Point is a value of a metric at a time since the process started.
type Point struct {
	MS    int64
	Value int64
}

// Series is a metric's values in sample order. A sample without a value
// for it, or a stretch with no samples, is a gap: Segments never span one.
type Series struct {
	Name, Unit string
	Group      string
	Segments   [][]Point
	Summary    Summary
}

// Summary sums up a metric, always from every sample, never from what a
// chart draws.
type Summary struct {
	Present, Missing int
	First, Last      Point
	Peak             Point
	Net              int64
}

// Gap is a stretch of the timeline without samples, or samples dropped.
type Gap struct {
	FromMS, ToMS int64
	Why          string
}

// GCInterval counts the collections between two samples.
type GCInterval struct {
	FromMS, ToMS int64
	Count        int64
}

// Analysis is what a report shows of a run, computed from its files.
type Analysis struct {
	Run       *Run
	Series    []*Series
	Gaps      []Gap
	GC        []GCInterval
	GCTotal   int64
	Agents    []AgentSummary
	HeapDiff  *HeapDiff
	DiffError string
	StartMS   int64
	EndMS     int64
}

// AgentSummary sums up one process of agents.csv.
type AgentSummary struct {
	PID, Agent, Root, Depth, Image, State, Created, Exited, ExitCode, Error string
	PeakPrivate, PeakWorkingSet, LastPrivate                                int64
	Samples                                                                 int
}

// Analyze computes what the report shows: each numeric column of
// samples.csv as a series, the gaps, the collections per interval, the
// Agents' processes, and the change between the first and the last heap
// snapshot.
func Analyze(r *Run) *Analysis {
	a := &Analysis{Run: r}
	c := r.Samples
	ms := make([]int64, len(c.Rows))
	for i := range c.Rows {
		ms[i], _ = c.Int(i, "elapsed_ms")
	}
	if len(ms) > 0 {
		a.StartMS, a.EndMS = ms[0], ms[len(ms)-1]
	}
	// Stretches without samples: well over the interval between two.
	interval := r.Meta.Sampling.IntervalMS
	broken := make([]bool, len(ms)) // a gap before sample i
	for i := 1; i < len(ms); i++ {
		if interval > 0 && float64(ms[i]-ms[i-1]) > 2.5*float64(interval) {
			broken[i] = true
			a.Gaps = append(a.Gaps, Gap{FromMS: ms[i-1], ToMS: ms[i], Why: fmt.Sprintf("no samples for %s (the interval is %s)", formatMS(ms[i]-ms[i-1]), formatMS(interval))})
		}
		d0, _ := c.Int(i-1, "dropped")
		d1, _ := c.Int(i, "dropped")
		if d1 > d0 {
			a.Gaps = append(a.Gaps, Gap{FromMS: ms[i-1], ToMS: ms[i], Why: fmt.Sprintf("%d samples dropped: the disk was too slow", d1-d0)})
		}
	}
	for _, col := range c.Header {
		unit := r.Unit(col)
		switch {
		case col == "seq" || col == "elapsed_ms" || col == "dropped":
			continue
		case unit != UnitBytes && unit != UnitCount:
			continue
		}
		s := &Series{Name: col, Unit: unit, Group: groupOf(col)}
		var seg []Point
		for i := range c.Rows {
			v, ok := c.Int(i, col)
			if broken[i] && len(seg) > 0 {
				s.Segments, seg = append(s.Segments, seg), nil
			}
			if !ok {
				s.Summary.Missing++
				if len(seg) > 0 {
					s.Segments, seg = append(s.Segments, seg), nil
				}
				continue
			}
			p := Point{ms[i], v}
			if s.Summary.Present == 0 {
				s.Summary.First, s.Summary.Peak = p, p
			}
			if v > s.Summary.Peak.Value {
				s.Summary.Peak = p
			}
			s.Summary.Last = p
			s.Summary.Present++
			seg = append(seg, p)
		}
		if len(seg) > 0 {
			s.Segments = append(s.Segments, seg)
		}
		s.Summary.Net = s.Summary.Last.Value - s.Summary.First.Value
		if s.Summary.Present > 0 && s.Summary.Missing > 0 {
			a.Gaps = append(a.Gaps, Gap{FromMS: a.StartMS, ToMS: a.EndMS, Why: fmt.Sprintf("%s has no value in %d of %d samples", col, s.Summary.Missing, len(c.Rows))})
		}
		if s.Summary.Present > 0 {
			a.Series = append(a.Series, s)
		}
	}
	if c.Has("go_num_gc") {
		for i := 1; i < len(c.Rows); i++ {
			g0, ok0 := c.Int(i-1, "go_num_gc")
			g1, ok1 := c.Int(i, "go_num_gc")
			if ok0 && ok1 && g1 > g0 {
				a.GC = append(a.GC, GCInterval{FromMS: ms[i-1], ToMS: ms[i], Count: g1 - g0})
				a.GCTotal += g1 - g0
			}
		}
	}
	if r.Agents != nil {
		a.agents()
	}
	if len(r.Snapshots) >= 2 {
		dir := filepath.Join(r.Dir, SnapshotsDir)
		first, last := r.Snapshots[0], r.Snapshots[len(r.Snapshots)-1]
		d, err := DiffFiles(filepath.Join(dir, first.File), filepath.Join(dir, last.File), 8, false)
		if err != nil {
			a.DiffError = err.Error()
		} else {
			a.HeapDiff = d
		}
	}
	return a
}

// agents sums up agents.csv by process, and adds the total of their
// private bytes at each sample as a series.
func (a *Analysis) agents() {
	c := a.Run.Agents
	by := map[string]*AgentSummary{}
	var order []string
	total := map[int64]int64{} // by elapsed ms
	for i := range c.Rows {
		pid := c.Get(i, "pid")
		if pid == "" {
			continue // "unavailable" rows
		}
		key := pid + "/" + c.Get(i, "created")
		s := by[key]
		if s == nil {
			s = &AgentSummary{PID: pid, Agent: c.Get(i, "agent"), Root: c.Get(i, "root_pid"), Depth: c.Get(i, "depth"), Created: c.Get(i, "created")}
			by[key] = s
			order = append(order, key)
		}
		if im := c.Get(i, "image"); s.Image == "" {
			s.Image = im // a registered Agent is named at its first listing
		}
		s.State = c.Get(i, "state")
		if e := c.Get(i, "error"); e != "" {
			s.Error = e
		}
		if x := c.Get(i, "exited"); x != "" {
			s.Exited, s.ExitCode = x, c.Get(i, "exit_code")
		}
		if v, ok := c.Int(i, "private_bytes"); ok {
			s.Samples++
			s.PeakPrivate, s.LastPrivate = max(s.PeakPrivate, v), v
			ms, _ := c.Int(i, "elapsed_ms")
			total[ms] += v
		}
		if v, ok := c.Int(i, "working_set_bytes"); ok {
			s.PeakWorkingSet = max(s.PeakWorkingSet, v)
		}
	}
	for _, k := range order {
		a.Agents = append(a.Agents, *by[k])
	}
	if len(total) == 0 {
		return
	}
	keys := make([]int64, 0, len(total))
	for k := range total {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	s := &Series{Name: "agents_private_bytes (sum)", Unit: UnitBytes, Group: "Agents"}
	var seg []Point
	for _, k := range keys {
		p := Point{k, total[k]}
		if len(seg) == 0 {
			s.Summary.First, s.Summary.Peak = p, p
		}
		if p.Value > s.Summary.Peak.Value {
			s.Summary.Peak = p
		}
		s.Summary.Last = p
		s.Summary.Present++
		seg = append(seg, p)
	}
	s.Segments = [][]Point{seg}
	s.Summary.Net = s.Summary.Last.Value - s.Summary.First.Value
	a.Series = append(a.Series, s)
}

func groupOf(col string) string {
	switch {
	case strings.HasPrefix(col, "go_"):
		return "Go runtime"
	case strings.HasPrefix(col, "proc_"):
		return "Process"
	case strings.HasPrefix(col, "wb_"):
		return "Workbench"
	}
	return "Other"
}

// Downsample keeps at most about max points of the segments for drawing:
// per bucket of time, the lowest and the highest point, so that every
// peak stays.
func Downsample(segs [][]Point, from, to int64, max int) [][]Point {
	n := 0
	for _, s := range segs {
		n += len(s)
	}
	if n <= max || max < 4 || to <= from {
		return segs
	}
	buckets := max / 2
	bucket := func(ms int64) int {
		return int(float64(ms-from) / float64(to-from+1) * float64(buckets))
	}
	var out [][]Point
	for _, seg := range segs {
		var o []Point
		for i := 0; i < len(seg); {
			b := bucket(seg[i].MS)
			lo, hi := i, i
			j := i
			for ; j < len(seg) && bucket(seg[j].MS) == b; j++ {
				if seg[j].Value < seg[lo].Value {
					lo = j
				}
				if seg[j].Value > seg[hi].Value {
					hi = j
				}
			}
			if lo > hi {
				lo, hi = hi, lo
			}
			o = append(o, seg[lo])
			if hi != lo {
				o = append(o, seg[hi])
			}
			i = j
		}
		out = append(out, o)
	}
	return out
}

// FormatValue writes a value in its unit: bytes in binary units, the rest
// as an integer.
func FormatValue(v int64, unit string) string {
	if unit == UnitBytes {
		return FormatBytes(v)
	}
	return strconv.FormatInt(v, 10)
}

// FormatChange is FormatValue with a sign.
func FormatChange(v int64, unit string) string {
	if unit == UnitBytes {
		return FormatSigned(v)
	}
	if v > 0 {
		return "+" + strconv.FormatInt(v, 10)
	}
	return strconv.FormatInt(v, 10)
}

func formatMS(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	s := float64(ms) / 1000
	if s < 120 {
		return strconv.FormatFloat(math.Round(s*10)/10, 'f', -1, 64) + "s"
	}
	return fmt.Sprintf("%dm%02ds", int(s)/60, int(s)%60)
}
