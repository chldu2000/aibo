package memprof

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeRun writes a run directory by hand: meta.json, samples.csv with
// the columns (units by name: _bytes or count), and phases.
func writeRun(t *testing.T, dir string, meta Meta, header []string, rows [][]string, phases [][]string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	for _, h := range header {
		unit := UnitCount
		switch {
		case strings.HasSuffix(h, "_bytes"):
			unit = UnitBytes
		case h == "run_id" || h == "time":
			unit = UnitText
		}
		meta.Columns = append(meta.Columns, Column{Name: h, Unit: unit, File: SamplesFile})
	}
	if meta.FormatVersion == 0 {
		meta.FormatVersion = FormatVersion
	}
	if err := writeJSON(filepath.Join(dir, MetaFile), meta); err != nil {
		t.Fatal(err)
	}
	write := func(name string, all [][]string) {
		var b bytes.Buffer
		w := csv.NewWriter(&b)
		w.WriteAll(all)
		if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(SamplesFile, append([][]string{header}, rows...))
	if phases != nil {
		h := []string{"run_id", "seq", "time", "elapsed_ms", "sample_seq", "kind", "name", "detail"}
		write(PhasesFile, append([][]string{h}, phases...))
	}
}

func report(t *testing.T, dir string, maxPoints int) (*Analysis, string) {
	t.Helper()
	r, err := LoadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := Analyze(r)
	var b bytes.Buffer
	if err := WriteReport(&b, a, maxPoints); err != nil {
		t.Fatal(err)
	}
	return a, b.String()
}

// A run of the Go runtime alone, as on a platform without the others.
func TestReportGoOnly(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(Options{Config: Config{Dir: dir, Interval: MinInterval}, Probes: []Probe{GoRuntime{}}})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * MinInterval)
	s.Stop()
	a, html := report(t, dir, 0)
	if len(a.Series) != len(goColumns) || a.Agents != nil || a.HeapDiff != nil {
		t.Fatalf("series %d, agents %v", len(a.Series), a.Agents)
	}
	for _, want := range []string{"go_heap_inuse_bytes", "go_goroutines", "<svg", "complete"} {
		if !strings.Contains(html, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, not := range []string{"Agent processes", "Scenarios", "Heap snapshots", "http://", "https://", "<script"} {
		if strings.Contains(html, not) {
			t.Errorf("has %q", not)
		}
	}
}

func TestReportStatistics(t *testing.T) {
	dir := t.TempDir()
	h := []string{"run_id", "seq", "time", "elapsed_ms", "dropped", "go_heap_alloc_bytes", "go_num_gc", "wb_messages"}
	rows := [][]string{
		{"r", "0", "", "1000", "0", "10485760", "0", "1"},
		{"r", "1", "", "2000", "0", "31457280", "0", "2"},
		{"r", "2", "", "3000", "0", "20971520", "2", ""},
		{"r", "3", "", "4000", "1", "", "2", "4"},
		{"r", "4", "", "9000", "1", "52428800", "5", "4"}, // 5s after the last: a gap
	}
	writeRun(t, dir, Meta{RunID: "stats", Status: StatusComplete, Sampling: SamplingConfig{IntervalMS: 1000}}, h, rows, nil)
	a, html := report(t, dir, 0)
	var heap, msgs *Series
	for _, s := range a.Series {
		switch s.Name {
		case "go_heap_alloc_bytes":
			heap = s
		case "wb_messages":
			msgs = s
		}
	}
	if heap == nil || msgs == nil {
		t.Fatalf("series %+v", a.Series)
	}
	sum := heap.Summary
	if sum.First.Value != 10<<20 || sum.Peak.Value != 50<<20 || sum.Peak.MS != 9000 || sum.Last.Value != 50<<20 || sum.Net != 40<<20 || sum.Missing != 1 || sum.Present != 4 {
		t.Fatalf("heap summary %+v", sum)
	}
	// The missing value and the gap each break the line: heap 10 30 20 |
	// 50, messages 1 2 | 4 | 4.
	if len(heap.Segments) != 2 || len(msgs.Segments) != 3 {
		t.Fatalf("segments %d %d", len(heap.Segments), len(msgs.Segments))
	}
	if a.GCTotal != 5 || len(a.GC) != 2 || a.GC[1].FromMS != 4000 || a.GC[1].Count != 3 {
		t.Fatalf("gc %+v", a.GC)
	}
	whys := ""
	for _, g := range a.Gaps {
		whys += g.Why + "\n"
	}
	for _, want := range []string{"no samples for 5s", "1 samples dropped", "go_heap_alloc_bytes has no value in 1 of 5"} {
		if !strings.Contains(whys, want) {
			t.Errorf("no gap %q in\n%s", want, whys)
		}
	}
	// Bytes and counts are written apart.
	for _, want := range []string{"50.0 MiB", "&#43;40.0 MiB", `<td>count</td>`, `<rect class="gap"`} {
		if !strings.Contains(html, want) {
			t.Errorf("no %q", want)
		}
	}
	if a.Run.Status() != StatusComplete {
		t.Fatal(a.Run.Status())
	}
}

func TestReportEscapes(t *testing.T) {
	dir := t.TempDir()
	evil := `<script>alert("x")</script> & 'q'`
	h := []string{"run_id", "seq", "time", "elapsed_ms", "dropped", "go_sys_bytes"}
	writeRun(t, dir, Meta{RunID: evil, Status: StatusRunning, Extra: map[string]string{"note": evil}}, h,
		[][]string{{"r", "0", "", "0", "0", "1"}, {"r", "1", "", "10", "0", "2"}},
		[][]string{{"r", "0", "", "5", "1", PhaseMark, evil, evil}})
	_, html := report(t, dir, 0)
	if strings.Contains(html, "<script>") || strings.Contains(html, `alert("x")`) {
		t.Fatal("unescaped")
	}
	if !strings.Contains(html, "&lt;script&gt;") || !strings.Contains(html, "incomplete") {
		t.Fatalf("escaped name or status missing")
	}
}

func TestDownsampleKeepsPeaks(t *testing.T) {
	var seg []Point
	for i := range 10000 {
		v := int64(i % 7)
		if i == 7777 {
			v = 1000
		}
		if i == 1234 {
			v = -50
		}
		seg = append(seg, Point{int64(i), v})
	}
	out := Downsample([][]Point{seg}, 0, 9999, 600)
	n, peak, low := 0, int64(0), int64(0)
	for _, s := range out {
		n += len(s)
		for i, p := range s {
			peak, low = max(peak, p.Value), min(low, p.Value)
			if i > 0 && p.MS < s[i-1].MS {
				t.Fatal("out of order")
			}
		}
	}
	if n > 600 || peak != 1000 || low != -50 {
		t.Fatalf("%d points, peak %d, low %d", n, peak, low)
	}
	short := [][]Point{{{0, 1}, {1, 2}}}
	if got := Downsample(short, 0, 1, 600); len(got[0]) != 2 {
		t.Fatal(got)
	}
}

// A complete run: process, workbench, Agents, phases, scenarios and
// snapshots.
func TestReportComplete(t *testing.T) {
	dir := t.TempDir()
	s := launch(t, map[string]string{EnvDir: dir, EnvAddr: "127.0.0.1:0"})
	cmd := childCommand("sleep:600")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.Agents.Register("test", cmd.Process.Pid)
	TakeSnapshot(s.Sampler, "a", true, s.Build)
	time.Sleep(300 * time.Millisecond)
	s.Sampler.Mark(PhaseMark, "middle", "")
	cmd.Wait()
	s.Sampler.Mark(PhaseMark, "after the child", "")
	TakeSnapshot(s.Sampler, "b", true, s.Build)
	writeJSON(filepath.Join(dir, ScenariosFile), ScenarioReport{Version: ScenarioSetVersion, GCPolicy: GCSnapshot,
		Results: []ScenarioResult{{Name: ScenarioIdle, Status: ScenarioFailed, Error: "timed out"}}})
	s.Stop()
	a, html := report(t, dir, 0)
	if a.HeapDiff == nil || len(a.Run.Snapshots) != 2 {
		t.Fatalf("diff %v %s", a.HeapDiff, a.DiffError)
	}
	for _, want := range []string{"Heap snapshots", "Last minus first", "Scenarios", "timed out", "middle", "Phases"} {
		if !strings.Contains(html, want) {
			t.Errorf("no %q", want)
		}
	}
	if isWindows() {
		if len(a.Agents) != 1 || a.Agents[0].Exited == "" || !strings.Contains(html, "Agent processes") || !strings.Contains(html, "proc_private_bytes") {
			t.Errorf("agents %+v", a.Agents)
		}
	}
}
