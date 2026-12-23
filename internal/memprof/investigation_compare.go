package memprof

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

func loadInvestigation(root string) (*investigation, error) {
	var plan investigationPlan
	if err := readInvestigationJSON(filepath.Join(root, "plan.json"), &plan); err != nil {
		return nil, err
	}
	if plan.Version != 1 || plan.Repeat < 1 || plan.Repeat > 100 || len(plan.Scenarios) == 0 {
		return nil, fmt.Errorf("invalid investigation plan")
	}
	result := &investigation{Version: plan.Version, Repeat: plan.Repeat, Status: "complete"}
	seen := map[string]bool{}
	for _, name := range plan.Scenarios {
		if seen[name] {
			return nil, fmt.Errorf("duplicate experiment %s", name)
		}
		seen[name] = true
		e := experiment{Name: name, Status: "complete"}
		switch {
		case plan.Errors[name] != "":
			e.Status = "failed"
			e.Problem = plan.Errors[name]
		case !slices.Contains(plan.Finished, name):
			e.Status = "incomplete"
			e.Problem = "experiment did not finish"
		default:
			if err := readExperiment(root, &e, plan.Repeat); err != nil {
				e.Status = "incomplete"
				e.Problem = err.Error()
			}
		}
		if e.Problem != "" {
			result.Status = "incomplete"
			result.Problems = append(result.Problems, name+": "+e.Problem)
		}
		result.Suites = append(result.Suites, e)
	}
	return result, nil
}

func (out *investigation) compare(base *investigation) {
	if base.Status != "complete" && base.Status != "compared" && base.Status != "warn" {
		out.Problems = append(out.Problems, "incomplete baseline")
		out.Status = "incomplete"
		return
	}
	mismatch := func(reason string) {
		out.Problems = append(out.Problems, reason)
		if out.Status != "incomplete" {
			out.Status = "incomparable"
		}
	}
	if base.Version != out.Version || base.Repeat != out.Repeat {
		mismatch("scenario version or repeat count changed")
		return
	}
	if len(base.Suites) != len(out.Suites) {
		mismatch("different experiment selection")
		return
	}
	for i := range out.Suites {
		e := &out.Suites[i]
		if e.Status != "complete" {
			continue
		}
		index := slices.IndexFunc(base.Suites, func(b experiment) bool { return b.Name == e.Name })
		if index < 0 {
			mismatch("missing baseline for " + e.Name)
			e.Status = "incomparable"
			continue
		}
		b := base.Suites[index]
		if b.Status != "complete" && b.Status != "compared" && b.Status != "warn" {
			e.Status = "incomplete"
			out.Status = "incomplete"
			out.Problems = append(out.Problems, "incomplete baseline for "+e.Name)
			continue
		}
		e.BaselineBuild = b.Build.Label()
		e.BaselineMyGO = b.MyGO
		if !maps.Equal(e.Conditions, b.Conditions) || !slices.EqualFunc(e.Rows, b.Rows, func(x, y measurement) bool { return x.Case == y.Case && x.Metric == y.Metric }) {
			e.Status = "incomparable"
			e.Problem = "platform, input, geometry, GC, sampling or metric set differs"
			mismatch(e.Name + ": " + e.Problem)
			continue
		}
		e.Status = "compared"
		for j := range e.Rows {
			m := &e.Rows[j]
			prior := b.Rows[j]
			if len(prior.Values) != base.Repeat || (prior.Median == nil && prior.Status != "unsampled") {
				m.Status = "incomplete"
				e.Status = "incomplete"
				out.Status = "incomplete"
				out.Problems = append(out.Problems, "missing baseline values for "+e.Name+" "+m.Case+" "+m.Metric)
				continue
			}
			if m.Status == "unsampled" || prior.Status == "unsampled" || m.Median == nil || prior.Median == nil {
				m.Status = "unsampled"
				continue
			}
			m.Base = prior.Median
			change := *m.Median - *m.Base
			m.Change = &change
			m.Status = "compared"
			metric := strings.TrimPrefix(m.Metric, "before_")
			switch metric {
			case "Private", "private", "after_private", "final_peak_private", "idle_peak_private":
				metric = "proc_private_bytes"
			}
			if threshold, ok := DefaultThresholds[metric]; ok {
				// Double both sides for exact half-byte medians on even repeat counts.
				if threshold.Abs != nil {
					threshold.Abs = i64(2 * *threshold.Abs)
				}
				if warn, _ := threshold.judge(delta(int64(*m.Base*2), int64(*m.Median*2))); warn {
					m.Status = "warn"
					if e.Status != "incomplete" {
						e.Status = "warn"
					}
					if out.Status == "complete" {
						out.Status = "warn"
					}
				}
			}
		}
	}
	if out.Status == "complete" {
		out.Status = "compared"
	}
}
