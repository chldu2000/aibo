package memprof

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"
)

// Threshold is when a metric's increase warns: by more than Abs (in the
// metric's unit) and by more than Rel (a fraction: 0.1 is 10%). A bound
// left out does not count; with both out the metric never warns.
type Threshold struct {
	Abs *int64   `json:"abs,omitempty"`
	Rel *float64 `json:"rel,omitempty"`
}

// Thresholds are by metric (a samples.csv column).
type Thresholds map[string]Threshold

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }

// DefaultThresholds warn on the system's and the heap's view growing by
// more than 10% and a few MiB.
var DefaultThresholds = Thresholds{
	"proc_private_bytes":     {Abs: i64(16 << 20), Rel: f64(0.10)},
	"proc_working_set_bytes": {Abs: i64(32 << 20), Rel: f64(0.15)},
	"go_heap_inuse_bytes":    {Abs: i64(8 << 20), Rel: f64(0.10)},
	"go_sys_bytes":           {Abs: i64(16 << 20), Rel: f64(0.10)},
}

// DefaultCompareMetrics are the metrics compared unless told otherwise.
var DefaultCompareMetrics = []string{"proc_private_bytes", "proc_working_set_bytes", "go_heap_inuse_bytes", "go_heap_alloc_bytes", "go_sys_bytes", "go_goroutines"}

// ReadThresholds reads thresholds from a JSON file of the form
// {"proc_private_bytes": {"abs": 16777216, "rel": 0.1}}.
func ReadThresholds(path string) (Thresholds, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var t Thresholds
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return t, nil
}

// Delta compares a value: Abs = candidate - base, Rel = Abs / base, nil
// when the base is zero.
type Delta struct {
	Base   int64    `json:"base"`
	Cand   int64    `json:"candidate"`
	Abs    int64    `json:"abs"`
	Rel    *float64 `json:"rel"`
	Warned bool     `json:"warned,omitempty"`
}

func delta(base, cand int64) Delta {
	d := Delta{Base: base, Cand: cand, Abs: cand - base}
	if base != 0 {
		d.Rel = f64(float64(d.Abs) / float64(abs(base)))
	}
	return d
}

// MetricCompare compares a metric in one scenario: its peak, its value at
// the end, and how much it grew from the start to the end.
type MetricCompare struct {
	Metric string `json:"metric"`
	Unit   string `json:"unit"`
	Peak   Delta  `json:"peak"`
	End    Delta  `json:"end"`
	Growth Delta  `json:"growth"`
	// Notes say what the thresholds could not judge.
	Notes []string `json:"notes,omitempty"`
}

// ScenarioCompare is one scenario of both runs.
type ScenarioCompare struct {
	Name     string          `json:"name"`
	Compared bool            `json:"compared"`
	Reason   string          `json:"reason,omitempty"`
	Metrics  []MetricCompare `json:"metrics,omitempty"`
	Warned   bool            `json:"warned"`
}

// RunSummary names a compared run.
type RunSummary struct {
	Dir      string   `json:"dir"`
	RunID    string   `json:"run_id"`
	Build    string   `json:"build"`
	Platform Platform `json:"platform"`
	Status   string   `json:"status"`
}

// The verdicts of a comparison.
const (
	VerdictPass         = "pass"         // compared everything, no warning
	VerdictWarn         = "warn"         // compared everything, some warnings
	VerdictIncomplete   = "incomplete"   // a scenario failed, or samples are missing
	VerdictIncomparable = "incomparable" // the runs were not made alike
)

// Comparison is a candidate run against a baseline.
type Comparison struct {
	Base       RunSummary        `json:"base"`
	Candidate  RunSummary        `json:"candidate"`
	Verdict    string            `json:"verdict"`
	Problems   []string          `json:"problems,omitempty"`
	Scenarios  []ScenarioCompare `json:"scenarios"`
	Warned     []string          `json:"warned_scenarios,omitempty"`
	Thresholds Thresholds        `json:"thresholds"`
}

func summarize(r *Run) RunSummary {
	return RunSummary{Dir: r.Dir, RunID: r.Meta.RunID, Build: r.Meta.Build.Label(), Platform: r.Meta.Platform, Status: r.Status()}
}

// Compare compares a candidate run with a baseline, scenario by scenario.
// Runs that were not made alike (platform, scenario set, data, sampling,
// GC policy) are not compared at all; a scenario that failed in either,
// or a metric with samples missing in it, is not compared and keeps the
// comparison from passing.
func Compare(base, cand *Run, th Thresholds, metrics []string) *Comparison {
	if th == nil {
		th = DefaultThresholds
	}
	if len(metrics) == 0 {
		metrics = DefaultCompareMetrics
	}
	c := &Comparison{Base: summarize(base), Candidate: summarize(cand), Thresholds: th}
	c.Problems = compatible(base, cand)
	if len(c.Problems) > 0 {
		c.Verdict = VerdictIncomparable
		return c
	}
	incomplete := false
	for _, r := range []*Run{base, cand} {
		if st := r.Status(); st != StatusComplete {
			c.Problems = append(c.Problems, fmt.Sprintf("%s: the run is %s (%d dropped, %d failed to write)", r.Dir, st, r.Meta.Dropped, r.Meta.WriteFailures))
			incomplete = true
		}
		if !r.Scenarios.Complete {
			c.Problems = append(c.Problems, r.Dir+": not every scenario ran")
			incomplete = true
		}
	}
	for _, name := range ScenarioNames {
		b, bok := base.Scenarios.Result(name)
		k, kok := cand.Scenarios.Result(name)
		if !bok && !kok {
			continue
		}
		sc := ScenarioCompare{Name: name}
		switch {
		case !bok || !kok:
			sc.Reason = "ran in one run only"
		case b.Status != ScenarioPassed:
			sc.Reason = "baseline " + b.Status + ": " + b.Error
		case k.Status != ScenarioPassed:
			sc.Reason = "candidate " + k.Status + ": " + k.Error
		default:
			sc.Compared = true
		}
		if sc.Compared {
			for _, m := range metrics {
				mc, reason := compareMetric(base, cand, b, k, m, th[m])
				if reason != "" {
					sc.Compared, sc.Reason = false, reason
					break
				}
				if mc.Peak.Warned || mc.End.Warned {
					sc.Warned = true
				}
				sc.Metrics = append(sc.Metrics, mc)
			}
		}
		if !sc.Compared {
			incomplete = true
			sc.Metrics, sc.Warned = nil, false
		}
		if sc.Warned {
			c.Warned = append(c.Warned, name)
		}
		c.Scenarios = append(c.Scenarios, sc)
	}
	switch {
	case incomplete:
		c.Verdict = VerdictIncomplete
	case len(c.Warned) > 0:
		c.Verdict = VerdictWarn
	default:
		c.Verdict = VerdictPass
	}
	return c
}

// compatible says why two runs cannot be compared, if they cannot.
func compatible(base, cand *Run) []string {
	var p []string
	b, k := base.Meta, cand.Meta
	if base.Scenarios == nil || cand.Scenarios == nil {
		return []string{"both runs must have run the scenarios (scenarios.json)"}
	}
	if b.FormatVersion != k.FormatVersion {
		p = append(p, fmt.Sprintf("file format %d and %d", b.FormatVersion, k.FormatVersion))
	}
	if b.Platform.OS != k.Platform.OS || b.Platform.Arch != k.Platform.Arch {
		p = append(p, fmt.Sprintf("platform %s/%s and %s/%s", b.Platform.OS, b.Platform.Arch, k.Platform.OS, k.Platform.Arch))
	}
	bs, ks := base.Scenarios, cand.Scenarios
	if bs.Version != ks.Version {
		p = append(p, fmt.Sprintf("scenario set %s and %s", bs.Version, ks.Version))
	}
	if bs.Params != ks.Params {
		p = append(p, fmt.Sprintf("data and work %+v and %+v", bs.Params, ks.Params))
	}
	if b.Sampling.IntervalMS != k.Sampling.IntervalMS {
		p = append(p, fmt.Sprintf("sampling interval %dms and %dms", b.Sampling.IntervalMS, k.Sampling.IntervalMS))
	}
	if bs.GCPolicy != ks.GCPolicy {
		p = append(p, fmt.Sprintf("GC policy %q and %q", bs.GCPolicy, ks.GCPolicy))
	}
	return p
}

// window is a metric's values from a scenario's start sample to its end
// sample; ok is false, with why, when any is missing.
func window(r *Run, res ScenarioResult, metric string) (vals []int64, why string) {
	c := r.Samples
	if !c.Has(metric) {
		return nil, fmt.Sprintf("%s has no %s", r.Dir, metric)
	}
	missing := 0
	for i := range c.Rows {
		seq, _ := c.Int(i, "seq")
		if seq < res.StartSample || seq > res.EndSample {
			continue
		}
		v, ok := c.Int(i, metric)
		if !ok {
			missing++
			continue
		}
		vals = append(vals, v)
	}
	if missing > 0 || len(vals) < 2 {
		return nil, fmt.Sprintf("%s: %s lacks %d of its samples in %s", r.Dir, metric, missing, res.Name)
	}
	return vals, ""
}

func compareMetric(base, cand *Run, b, k ScenarioResult, metric string, th Threshold) (MetricCompare, string) {
	bv, why := window(base, b, metric)
	if why != "" {
		return MetricCompare{}, why
	}
	kv, why := window(cand, k, metric)
	if why != "" {
		return MetricCompare{}, why
	}
	peak := func(v []int64) int64 {
		m := v[0]
		for _, x := range v {
			m = max(m, x)
		}
		return m
	}
	mc := MetricCompare{Metric: metric, Unit: base.Unit(metric),
		Peak:   delta(peak(bv), peak(kv)),
		End:    delta(bv[len(bv)-1], kv[len(kv)-1]),
		Growth: delta(bv[len(bv)-1]-bv[0], kv[len(kv)-1]-kv[0])}
	for _, d := range []*Delta{&mc.Peak, &mc.End} {
		warned, note := th.judge(*d)
		d.Warned = warned
		if note != "" {
			mc.Notes = append(mc.Notes, note)
		}
	}
	return mc, ""
}

// judge says whether an increase is over the threshold: over each bound
// set, strictly. A relative bound cannot be judged when the base is zero:
// then the absolute one decides alone, and without it nothing warns.
func (t Threshold) judge(d Delta) (bool, string) {
	if t.Abs == nil && t.Rel == nil || d.Abs <= 0 {
		return false, ""
	}
	if t.Abs != nil && d.Abs <= *t.Abs {
		return false, ""
	}
	if t.Rel != nil {
		if d.Rel == nil {
			if t.Abs == nil {
				return false, "the baseline is 0: the relative change is unavailable, and no absolute threshold is set"
			}
			return true, "the baseline is 0: the absolute threshold decided alone"
		}
		if *d.Rel <= *t.Rel {
			return false, ""
		}
	}
	return true, ""
}

// WriteText writes the comparison for a terminal.
func (c *Comparison) WriteText(w io.Writer) {
	fmt.Fprintf(w, "baseline:  %s  build %s  %s/%s  (%s)\n", c.Base.RunID, c.Base.Build, c.Base.Platform.OS, c.Base.Platform.Arch, c.Base.Dir)
	fmt.Fprintf(w, "candidate: %s  build %s  %s/%s  (%s)\n", c.Candidate.RunID, c.Candidate.Build, c.Candidate.Platform.OS, c.Candidate.Platform.Arch, c.Candidate.Dir)
	fmt.Fprintf(w, "verdict:   %s\n", c.Verdict)
	for _, p := range c.Problems {
		fmt.Fprintln(w, "  ! "+p)
	}
	if len(c.Warned) > 0 {
		fmt.Fprintf(w, "warnings in: %v\n", c.Warned)
	}
	for _, s := range c.Scenarios {
		fmt.Fprintf(w, "\n%s", s.Name)
		if !s.Compared {
			fmt.Fprintf(w, ": not compared: %s\n", s.Reason)
			continue
		}
		if s.Warned {
			fmt.Fprint(w, "  WARN")
		}
		fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(tw, "metric\tvalue\tbaseline\tcandidate\tchange\trelative\t\t")
		for _, m := range s.Metrics {
			for _, q := range []struct {
				name string
				d    Delta
			}{{"peak", m.Peak}, {"end", m.End}, {"growth", m.Growth}} {
				rel := "n/a"
				if q.d.Rel != nil {
					rel = strconv.FormatFloat(*q.d.Rel*100, 'f', 1, 64) + "%"
				}
				flag := ""
				if q.d.Warned {
					flag = "WARN"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", m.Metric, q.name, FormatValue(q.d.Base, m.Unit), FormatValue(q.d.Cand, m.Unit), FormatChange(q.d.Abs, m.Unit), rel, flag)
			}
		}
		tw.Flush()
		for _, m := range s.Metrics {
			for _, n := range m.Notes {
				fmt.Fprintf(w, "  note (%s): %s\n", m.Metric, n)
			}
		}
	}
}
