package memprof

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInvestigationStatistics(t *testing.T) {
	for _, tc := range []struct {
		values []*int64
		median float64
	}{
		{[]*int64{i64(12), i64(1), i64(4)}, 4},
		{[]*int64{i64(12), nil, i64(1)}, 6.5},
	} {
		m := measurement{Values: tc.values}
		m.summarize(f64(2))
		if *m.Min != 1 || *m.Max != 12 || *m.Median != tc.median || *m.Adjacent != tc.median-2 {
			t.Fatal(m)
		}
	}
	missing := measurement{Values: []*int64{nil}}
	missing.summarize(f64(0))
	if missing.Median != nil || missing.Adjacent != nil {
		t.Fatal("missing treated as zero")
	}
}

func testInvestigation(value int64) *investigation {
	m := measurement{Case: "plain", Metric: "before_proc_private_bytes", Status: "observed", Values: []*int64{&value}}
	m.summarize(nil)
	return &investigation{Version: 1, Repeat: 1, Status: "complete", Suites: []experiment{{Name: "window", Status: "complete", Conditions: map[string]probeConditions{"id": {Width: 800, Height: 600, DPI: 96, GC: true}}, Rows: []measurement{m}}}}
}
func TestInvestigationComparison(t *testing.T) {
	for _, tc := range []struct {
		growth int64
		want   string
	}{{16, "compared"}, {17, "warn"}, {-20, "compared"}} {
		candidate := testInvestigation((100 + tc.growth) << 20)
		candidate.compare(testInvestigation(100 << 20))
		if candidate.Status != tc.want || *candidate.Suites[0].Rows[0].Change != float64(tc.growth<<20) {
			t.Fatal(candidate)
		}
	}
	for _, change := range []func(*probeConditions){
		func(c *probeConditions) { c.Width++ }, func(c *probeConditions) { c.DPI++ },
		func(c *probeConditions) { c.SHA256 = "different" }, func(c *probeConditions) { c.GC = false },
		func(c *probeConditions) { c.Sampling.IntervalMS++ }, func(c *probeConditions) { c.Platform.OS = "other" },
	} {
		base := testInvestigation(1)
		c := base.Suites[0].Conditions["id"]
		change(&c)
		base.Suites[0].Conditions["id"] = c
		candidate := testInvestigation(2)
		candidate.compare(base)
		if candidate.Status != "incomparable" || candidate.Suites[0].Rows[0].Change != nil {
			t.Fatal(candidate)
		}
	}
	for _, status := range []string{"incomplete", "incomparable"} {
		base := testInvestigation(1)
		if status == "incomplete" {
			base.Status = status
		} else {
			base.Version++
		}
		candidate := testInvestigation(2)
		candidate.compare(base)
		if candidate.Status != status {
			t.Fatal(candidate.Status)
		}
	}
}

func TestInvestigationIncompleteArchive(t *testing.T) {
	root := t.TempDir()
	plan := investigationPlan{Version: 1, Repeat: 1, Scenarios: []string{"window", "text", "stream"}, Finished: []string{"window"}, Errors: map[string]string{"text": "<script>failed</script>"}}
	b, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"plan.json", "window/probe.exe", "text/data/meta.json", "text/logs/report.html", "stream/a.log", "text/other.dll", "text/mygo/summary.csv", "window/x/samples.csv"} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	code, err := WriteInvestigation(root, "")
	if err != nil || code != 2 {
		t.Fatal(code, err)
	}
	var report investigation
	if err := readInvestigationJSON(filepath.Join(root, "summary.json"), &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != "incomplete" || len(report.Problems) != 3 || report.Suites[1].Status != "failed" {
		t.Fatal(report)
	}
	html, err := os.ReadFile(filepath.Join(root, "report.html"))
	if err != nil || strings.Contains(string(html), "<script>failed") {
		t.Fatal("unsafe HTML", err)
	}
	z, err := zip.OpenReader(filepath.Join(root, "investigation.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"plan.json", "report.html", "summary.csv", "summary.json", "window/x/samples.csv"}) {
		t.Fatal(names)
	}
}

func TestInvestigationRejectsPartialBaseline(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		mutate       func(*investigation)
	}{
		{"missing trials", "incomplete", func(b *investigation) { b.Suites[0].Rows[0].Values = nil }},
		{"failed suite", "incomplete", func(b *investigation) { b.Suites[0].Status = "failed" }},
		{"different repetitions", "incomparable", func(b *investigation) { b.Repeat++ }},
		{"different metrics", "incomparable", func(b *investigation) { b.Suites[0].Rows = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := testInvestigation(1)
			tc.mutate(base)
			candidate := testInvestigation(2)
			candidate.compare(base)
			if candidate.Status != tc.status || candidate.Suites[0].Rows[0].Change != nil {
				t.Fatal(candidate)
			}
		})
	}
}

func TestInvestigationMissingHotspot(t *testing.T) {
	base := testInvestigation(1)
	r := &base.Suites[0].Rows[0]
	r.Values[0] = nil
	r.Median = nil
	r.Status = "unsampled"
	candidate := testInvestigation(2)
	candidate.compare(base)
	m := candidate.Suites[0].Rows[0]
	if m.Status != "unsampled" || m.Change != nil {
		t.Fatal(m)
	}
}
