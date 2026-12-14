package memprof

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fixedRun writes a run of six samples with the metric's values, whose
// scenario idle spans samples 1 to 4.
func fixedRun(t *testing.T, label string, values []string, edit func(*Meta, *ScenarioReport)) *Run {
	t.Helper()
	dir := filepath.Join(t.TempDir(), label)
	h := []string{"run_id", "seq", "time", "elapsed_ms", "dropped", "proc_private_bytes"}
	var rows [][]string
	for i, v := range values {
		rows = append(rows, []string{label, strconv.Itoa(i), "", strconv.Itoa(i * 1000), "0", v})
	}
	meta := Meta{RunID: label, Status: StatusComplete, Platform: Platform{OS: "windows", Arch: "amd64"}, Sampling: SamplingConfig{IntervalMS: 1000},
		Build: Build{Revision: "rev-" + label}}
	sc := ScenarioReport{Version: ScenarioSetVersion, Params: DefaultScenarioParams, GCPolicy: GCSnapshot, Complete: true,
		Results: []ScenarioResult{{Name: ScenarioIdle, Status: ScenarioPassed, StartSample: 1, EndSample: 4}}}
	if edit != nil {
		edit(&meta, &sc)
	}
	writeRun(t, dir, meta, h, rows, nil)
	if err := writeJSON(filepath.Join(dir, ScenariosFile), sc); err != nil {
		t.Fatal(err)
	}
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// mib writes values in MiB as bytes.
func mib(v ...float64) []string {
	out := make([]string, len(v))
	for i, x := range v {
		out[i] = strconv.FormatInt(int64(x*(1<<20)), 10)
	}
	return out
}

var only = []string{"proc_private_bytes"}

func compare(t *testing.T, base, cand []string, th Thresholds) (*Comparison, *MetricCompare) {
	t.Helper()
	c := Compare(fixedRun(t, "base", base, nil), fixedRun(t, "cand", cand, nil), th, only)
	var buf bytes.Buffer
	c.WriteText(&buf) // never fails, whatever the verdict
	if len(c.Scenarios) == 0 || len(c.Scenarios[0].Metrics) == 0 {
		return c, nil
	}
	return c, &c.Scenarios[0].Metrics[0]
}

func TestCompareUnchanged(t *testing.T) {
	v := mib(100, 100, 120, 110, 105, 999)
	c, m := compare(t, v, v, nil)
	if c.Verdict != VerdictPass || m.Peak.Abs != 0 || *m.Peak.Rel != 0 {
		t.Fatalf("%s %+v", c.Verdict, m)
	}
	// Peak and end come from samples 1..4 only; growth is end - start.
	if m.Peak.Base != 120<<20 || m.End.Base != 105<<20 || m.Growth.Base != 5<<20 {
		t.Fatalf("%+v", m)
	}
	if c.Base.Build != "rev-base" || c.Candidate.Build != "rev-cand" {
		t.Fatalf("builds %q %q", c.Base.Build, c.Candidate.Build)
	}
}

func TestCompareImproved(t *testing.T) {
	c, m := compare(t, mib(0, 100, 200, 200, 200, 0), mib(0, 100, 150, 150, 150, 0), nil)
	if c.Verdict != VerdictPass || m.Peak.Abs != -50<<20 || *m.Peak.Rel != -0.25 || m.Peak.Warned {
		t.Fatalf("%s %+v", c.Verdict, m.Peak)
	}
}

func TestCompareOverThreshold(t *testing.T) {
	c, m := compare(t, mib(0, 100, 100, 100, 100, 0), mib(0, 100, 130, 130, 120, 0), nil)
	if c.Verdict != VerdictWarn || !m.Peak.Warned || !m.End.Warned || len(c.Warned) != 1 || c.Warned[0] != ScenarioIdle {
		t.Fatalf("%s %+v %v", c.Verdict, m, c.Warned)
	}
	var buf bytes.Buffer
	c.WriteText(&buf)
	if !strings.Contains(buf.String(), "WARN") || !strings.Contains(buf.String(), "rev-cand") {
		t.Fatalf("text:\n%s", buf.String())
	}
	// Only one bound over: no warning.
	th := Thresholds{"proc_private_bytes": {Abs: i64(50 << 20), Rel: f64(0.1)}}
	if c, _ := compare(t, mib(0, 100, 100, 100, 100, 0), mib(0, 100, 130, 130, 120, 0), th); c.Verdict != VerdictPass {
		t.Fatal(c.Verdict)
	}
}

// At the bound exactly is not over it.
func TestCompareAtThreshold(t *testing.T) {
	th := Thresholds{"proc_private_bytes": {Abs: i64(10 << 20), Rel: f64(0.1)}}
	c, m := compare(t, mib(0, 100, 100, 100, 100, 0), mib(0, 100, 110, 110, 110, 0), th)
	if c.Verdict != VerdictPass || m.Peak.Abs != 10<<20 || *m.Peak.Rel != 0.1 {
		t.Fatalf("%s %+v", c.Verdict, m.Peak)
	}
	c, _ = compare(t, mib(0, 100, 100, 100, 100, 0), mib(0, 100, 111, 111, 111, 0), th)
	if c.Verdict != VerdictWarn {
		t.Fatal(c.Verdict)
	}
}

func TestCompareZeroBaseline(t *testing.T) {
	zero, some := []string{"0", "0", "0", "0", "0", "0"}, mib(0, 0, 5, 5, 5, 0)
	_, m := compare(t, zero, some, Thresholds{"proc_private_bytes": {Rel: f64(0.1)}})
	if m.Peak.Rel != nil || m.Peak.Warned || len(m.Notes) == 0 || !strings.Contains(m.Notes[0], "unavailable") {
		t.Fatalf("relative only: %+v", m)
	}
	c, m := compare(t, zero, some, Thresholds{"proc_private_bytes": {Abs: i64(1 << 20), Rel: f64(0.1)}})
	if c.Verdict != VerdictWarn || !m.Peak.Warned || !strings.Contains(strings.Join(m.Notes, " "), "absolute threshold decided") {
		t.Fatalf("%s %+v", c.Verdict, m)
	}
	var buf bytes.Buffer
	c.WriteText(&buf)
	if !strings.Contains(buf.String(), "n/a") {
		t.Fatalf("text:\n%s", buf.String())
	}
}

func TestCompareIncompatible(t *testing.T) {
	v := mib(1, 1, 1, 1, 1, 1)
	base := fixedRun(t, "base", v, nil)
	for name, edit := range map[string]func(*Meta, *ScenarioReport){
		"interval": func(m *Meta, _ *ScenarioReport) { m.Sampling.IntervalMS = 500 },
		"platform": func(m *Meta, _ *ScenarioReport) { m.Platform.OS = "darwin" },
		"version":  func(_ *Meta, s *ScenarioReport) { s.Version = "0" },
		"data":     func(_ *Meta, s *ScenarioReport) { s.Params.LongMessages++ },
		"gc":       func(_ *Meta, s *ScenarioReport) { s.GCPolicy = GCNone },
	} {
		c := Compare(base, fixedRun(t, name, v, edit), nil, only)
		if c.Verdict != VerdictIncomparable || len(c.Problems) != 1 || len(c.Scenarios) != 0 {
			t.Errorf("%s: %s %q", name, c.Verdict, c.Problems)
		}
	}
	// A run without scenarios.
	plain := fixedRun(t, "plain", v, nil)
	plain.Scenarios = nil
	if c := Compare(base, plain, nil, only); c.Verdict != VerdictIncomparable {
		t.Errorf("no scenarios: %s", c.Verdict)
	}
}

func TestCompareFailedOrMissing(t *testing.T) {
	v := mib(1, 1, 1, 1, 1, 1)
	base := fixedRun(t, "base", v, nil)
	failed := fixedRun(t, "failed", v, func(_ *Meta, s *ScenarioReport) {
		s.Results[0].Status, s.Results[0].Error = ScenarioFailed, "timed out"
	})
	c := Compare(base, failed, nil, only)
	if c.Verdict != VerdictIncomplete || c.Scenarios[0].Compared || !strings.Contains(c.Scenarios[0].Reason, "timed out") {
		t.Fatalf("failed: %s %+v", c.Verdict, c.Scenarios)
	}
	gap := fixedRun(t, "gap", []string{"1", "1", "", "1", "1", "1"}, nil)
	c = Compare(base, gap, nil, only)
	if c.Verdict != VerdictIncomplete || !strings.Contains(c.Scenarios[0].Reason, "lacks 1") {
		t.Fatalf("missing: %s %+v", c.Verdict, c.Scenarios)
	}
	partial := fixedRun(t, "partial", v, func(m *Meta, _ *ScenarioReport) { m.Status, m.Dropped = StatusPartial, 2 })
	if c := Compare(base, partial, nil, only); c.Verdict != VerdictIncomplete {
		t.Fatalf("partial: %s", c.Verdict)
	}
}
