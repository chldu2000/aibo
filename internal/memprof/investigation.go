package memprof

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type investigationPlan struct {
	Version, Repeat     int
	Scenarios, Finished []string
	Errors              map[string]string
}

type investigation struct {
	Version, Repeat  int
	Status, Baseline string
	Problems         []string
	Suites           []experiment
}
type experiment struct {
	Name, Status, Problem, MyGO string
	Build                       Build
	BaselineBuild               string
	BaselineMyGO                string
	Conditions                  map[string]probeConditions
	Rows                        []measurement
}
type probeConditions struct {
	ScenarioSet, GCPolicy     string
	Platform                  Platform
	Sampling                  SamplingConfig
	Format                    int
	GC                        bool
	Bytes, Width, Height, DPI int
	SHA256                    string
	FontSize                  float64
}
type measurement struct {
	Case, Metric, Status                     string
	Values                                   []*int64
	Median, Min, Max, Adjacent, Base, Change *float64
}

func readInvestigationJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func readExperimentRun(dir, id string, snapshots int, e *experiment) error {
	var info struct {
		PID   int
		RunID string
		probeConditions
	}
	path := filepath.Join(dir, id)
	if err := readInvestigationJSON(filepath.Join(path, "probe.json"), &info); err != nil {
		return err
	}
	run, err := LoadRun(path)
	if err != nil {
		return err
	}
	m := run.Meta
	if m.RunID != id || info.RunID != id || m.PID != info.PID {
		return fmt.Errorf("%s: process or run identity mismatch", id)
	}
	if m.Status != StatusComplete || m.Dropped != 0 || m.WriteFailures != 0 || m.Samples == 0 ||
		m.Samples != int64(len(run.Samples.Rows)) || len(run.Problems) > 0 || len(run.Snapshots) != snapshots {
		return fmt.Errorf("%s: incomplete run or snapshot count mismatch %v", id, run.Problems)
	}
	for i := range run.Samples.Rows {
		seq, ok := run.Samples.Int(i, "seq")
		_, privateOK := run.Samples.Int(i, "proc_private_bytes")
		_, heapOK := run.Samples.Int(i, "go_heap_alloc_bytes")
		if !ok || seq != int64(i) || !privateOK || !heapOK {
			return fmt.Errorf("%s: missing sample %d", id, i)
		}
	}
	var marked []Phase
	for _, phase := range run.Phases {
		if phase.Kind == PhaseFail {
			return fmt.Errorf("%s: failed phase %s", id, phase.Name)
		}
		if phase.Kind == PhaseSnapshot {
			marked = append(marked, phase)
		}
	}
	if len(marked) != snapshots {
		return fmt.Errorf("%s: missing snapshot markers", id)
	}
	for index, s := range run.Snapshots {
		if s.Name != marked[index].Name || marked[index].SampleSeq < 0 || marked[index].SampleSeq >= m.Samples {
			return fmt.Errorf("%s: snapshot and phase disagree", id)
		}
		if s.PID != m.PID || s.RunID != id || s.File != filepath.Base(s.File) || !s.GC {
			return fmt.Errorf("%s: inconsistent GC snapshot", id)
		}
		file, err := os.Stat(filepath.Join(path, SnapshotsDir, s.File))
		if err != nil || file.Size() != s.Bytes || s.Bytes <= 0 {
			return fmt.Errorf("%s: missing or truncated %s", id, s.File)
		}
	}
	if len(e.Conditions) == 0 {
		e.Build = m.Build
	} else if e.Build != m.Build {
		return fmt.Errorf("%s: inconsistent builds", id)
	}
	c := info.probeConditions
	c.ScenarioSet = m.Extra["scenario_set"]
	c.GCPolicy = m.Extra["gc_policy"]
	c.Format = m.FormatVersion
	c.Platform = m.Platform
	c.Sampling = m.Sampling
	c.GC = true
	if m.Platform.OS == "" || m.Platform.Arch == "" || m.Sampling.IntervalMS <= 0 {
		return fmt.Errorf("%s: missing platform or sampling", id)
	}
	if !strings.HasPrefix(id, "go-") && (c.Width <= 0 || c.Height <= 0 || c.DPI <= 0) {
		return fmt.Errorf("%s: missing window conditions", id)
	}
	if (e.Name == "text" || e.Name == "stream" || e.Name == "retention") && len(c.SHA256) != 64 {
		return fmt.Errorf("%s: missing input hash", id)
	}
	if (e.Name == "stream" || e.Name == "retention") && c.Bytes != 200<<10 {
		return fmt.Errorf("%s: incomplete 200 KiB input", id)
	}
	e.Conditions[id] = c
	// Keep the existing per-process time series available offline.
	f, err := os.Create(filepath.Join(path, "report.html"))
	if err != nil {
		return err
	}
	err = WriteReport(f, Analyze(run), 300)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

type seriesSpec struct {
	group, label, id string
	snapshots        int
}

func experimentCases(name string, repeat int) (cases []seriesSpec, metrics []string) {
	add := func(group, label, id string, n int) { cases = append(cases, seriesSpec{group, label, id, n}) }
	switch name {
	case "window", "text":
		metrics = strings.Fields("before_proc_private_bytes before_proc_working_set_bytes before_go_sys_bytes before_region_Private after_go_heap_alloc_bytes")
		if name == "window" {
			for _, k := range strings.Fields("go-only go-idle mygo-window mygo-text mygo-widgets aibo-shell aibo-empty") {
				add("", k, k+"-0-%d", 1)
			}
		} else {
			metrics = append(metrics, "Live", "Glyph", "ParagraphFlat", "ParagraphCum")
			for _, kind := range []string{"plain", "reply"} {
				for _, kb := range []int{0, 1, 4, 16, 64, 128, 200, 256} {
					add(kind, fmt.Sprintf("%s %d KiB", kind, kb), fmt.Sprintf("%s-%d-%%d", kind, kb*1024), 1)
				}
			}
		}
	case "resize":
		metrics = strings.Fields("before_private before_heap before_regions after_private after_heap after_regions")
		for _, kind := range []string{"mygo-window", "aibo-empty"} {
			for _, step := range strings.Fields("800 1280 1920 max original min restore") {
				add(kind, kind+" "+step, kind+"-0-1", 1+7*repeat)
			}
		}
	case "stream":
		metrics = strings.Fields("Updates EmitMS LayoutMS final_peak_private final_allocated_since_start final_live final_glyph idle_live idle_glyph")
		for _, n := range []string{"1", "20", "100", "400", "1600"} {
			add("", n+" chunks", "stream-"+n+"-%d", 3)
		}
	case "retention":
		metrics = strings.Fields("Loaded Messages Content Private Live Glyph ParagraphFlat ParagraphCum")
		for _, step := range strings.Fields("open switch detached closed idle reopen") {
			add("", step, fmt.Sprintf("retention-0-%d", repeat), 6*repeat)
		}
	}
	return
}

func readExperiment(root string, e *experiment, repeat int) error {
	cases, metrics := experimentCases(e.Name, repeat)
	if len(cases) == 0 {
		return fmt.Errorf("unknown experiment")
	}
	dir := filepath.Join(root, e.Name)
	version, err := os.ReadFile(filepath.Join(dir, "mygo.txt"))
	if err != nil {
		return err
	}
	e.MyGO = strings.TrimSpace(string(version))
	file := "runs.csv"
	if e.Name == "resize" {
		file = "resize.csv"
	}
	table, err := ReadCSV(filepath.Join(dir, file))
	if err != nil {
		return err
	}
	if len(table.Rows) != repeat*len(cases) {
		return fmt.Errorf("expected %d records, got %d", repeat*len(cases), len(table.Rows))
	}
	e.Conditions = map[string]probeConditions{}
	byCase := map[string]map[int]int{}
	for i := range table.Rows {
		round := "Iteration"
		var label string
		switch e.Name {
		case "window":
			label = table.Get(i, "Kind")
		case "text":
			b, ok := table.Int(i, "Bytes")
			if !ok || b%1024 != 0 {
				return fmt.Errorf("invalid input length")
			}
			label = fmt.Sprintf("%s %d KiB", table.Get(i, "Kind"), b/1024)
		case "stream":
			label = table.Get(i, "Chunks") + " chunks"
		case "retention":
			round = "Round"
			label = table.Get(i, "Step")
		case "resize":
			round = "Round"
			label = table.Get(i, "Kind") + " " + table.Get(i, "Step")
		}
		r, ok := table.Int(i, round)
		if !ok || r < 1 || r > int64(repeat) {
			return fmt.Errorf("%s: invalid round", label)
		}
		if byCase[label] == nil {
			byCase[label] = map[int]int{}
		}
		if _, exists := byCase[label][int(r)]; exists {
			return fmt.Errorf("duplicate %s round %d", label, r)
		}
		byCase[label][int(r)] = i
	}
	prev := map[string]*float64{}
	for _, spec := range cases {
		if len(byCase[spec.label]) != repeat {
			return fmt.Errorf("missing %s", spec.label)
		}
		var first probeConditions
		for r := 1; r <= repeat; r++ {
			id := spec.id
			if strings.Contains(id, "%d") {
				id = fmt.Sprintf(id, r)
			}
			if _, ok := e.Conditions[id]; !ok {
				if err := readExperimentRun(dir, id, spec.snapshots, e); err != nil {
					return err
				}
			}
			c := e.Conditions[id]
			i := byCase[spec.label][r]
			if e.Name == "resize" {
				wantState := "normal"
				switch table.Get(i, "Step") {
				case "max":
					wantState = "maximized"
				case "min":
					wantState = "minimized"
				}
				if table.Get(i, "State") != wantState {
					return fmt.Errorf("%s: unexpected window state", spec.label)
				}
				if table.Get(i, "State") != "minimized" {
					w, wok := table.Int(i, "Width")
					h, hok := table.Int(i, "Height")
					if !wok || !hok || w <= 0 || h <= 0 {
						return fmt.Errorf("%s: missing client size", spec.label)
					}
					c.Width, c.Height = int(w), int(h)
				} else {
					c.Width, c.Height = 0, 0
				}
				if table.Get(i, "DPI") != strconv.Itoa(c.DPI) {
					return fmt.Errorf("DPI changed")
				}
				e.Conditions[spec.label] = c
			}
			if (e.Name == "text" || e.Name == "stream") && c.SHA256 != table.Get(i, "SHA256") {
				return fmt.Errorf("%s: input mismatch", id)
			}
			if e.Name == "text" && table.Get(i, "Bytes") != strconv.Itoa(c.Bytes) {
				return fmt.Errorf("%s: input size mismatch", id)
			}
			if r > 1 && first != c {
				return fmt.Errorf("%s: conditions changed between rounds", spec.label)
			}
			first = c
		}
		for _, key := range metrics {
			if !table.Has(key) {
				return fmt.Errorf("missing metric %s", key)
			}
			m := measurement{Case: spec.label, Metric: key, Status: "observed"}
			for r := 1; r <= repeat; r++ {
				i := byCase[spec.label][r]
				v, ok := table.Int(i, key)
				if !ok {
					if table.Get(i, key) != "" || !(strings.Contains(strings.ToLower(key), "glyph") || strings.HasPrefix(key, "Paragraph")) {
						return fmt.Errorf("%s: missing or invalid %s", spec.label, key)
					}
					m.Values = append(m.Values, nil)
					m.Status = "unsampled"
				} else {
					m.Values = append(m.Values, &v)
				}
			}
			k := spec.group + "/" + key
			m.summarize(prev[k])
			prev[k] = m.Median
			e.Rows = append(e.Rows, m)
		}
	}
	return nil
}

func (m *measurement) summarize(prev *float64) {
	var values []float64
	for _, v := range m.Values {
		if v != nil {
			values = append(values, float64(*v))
		}
	}
	if len(values) == 0 {
		return
	}
	slices.Sort(values)
	n := len(values)
	median := (values[(n-1)/2] + values[n/2]) / 2
	m.Min, m.Max, m.Median = &values[0], &values[n-1], &median
	if prev != nil {
		v := median - *prev
		m.Adjacent = &v
	}
}
