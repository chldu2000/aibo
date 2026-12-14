package memprof

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// CSV is a CSV file read whole, looked up by column name.
type CSV struct {
	Header []string
	Rows   [][]string
	index  map[string]int
}

// ReadCSV reads a CSV file written by a run. A last row cut short (the
// process died while writing it) is dropped.
func ReadCSV(path string) (*CSV, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	all, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("%s: no header", filepath.Base(path))
	}
	c := &CSV{Header: all[0], index: map[string]int{}}
	for i, h := range c.Header {
		c.index[h] = i
	}
	for _, row := range all[1:] {
		if len(row) == len(c.Header) {
			c.Rows = append(c.Rows, row)
		}
	}
	return c, nil
}

// Has says whether the file has a column.
func (c *CSV) Has(col string) bool {
	_, ok := c.index[col]
	return ok
}

// Get is a row's value of a column, "" when missing.
func (c *CSV) Get(row int, col string) string {
	i, ok := c.index[col]
	if !ok {
		return ""
	}
	return c.Rows[row][i]
}

// Int is a row's integer value of a column; ok is false when it is
// missing.
func (c *CSV) Int(row int, col string) (v int64, ok bool) {
	s := c.Get(row, col)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// Run is a run directory read back.
type Run struct {
	Dir     string
	Meta    Meta
	Samples *CSV
	Phases  []Phase
	// Agents is nil when the run did not track Agents' processes.
	Agents *CSV
	// Scenarios is nil when the run ran none.
	Scenarios *ScenarioReport
	// Snapshots are the heap snapshots of the run, in the order taken.
	Snapshots []SnapshotMeta
	// Problems are what could not be read of the optional files.
	Problems []string
}

// LoadRun reads a run directory. meta.json and samples.csv must be there;
// the rest is optional, and what of it cannot be read is in Problems.
func LoadRun(dir string) (*Run, error) {
	r := &Run{Dir: dir}
	var err error
	if r.Meta, err = ReadMeta(dir); err != nil {
		return nil, fmt.Errorf("reading %s: %w", MetaFile, err)
	}
	if r.Samples, err = ReadCSV(filepath.Join(dir, SamplesFile)); err != nil {
		return nil, fmt.Errorf("reading %s: %w", SamplesFile, err)
	}
	optional := func(name string, read func(string) error) {
		path := filepath.Join(dir, name)
		if err := read(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", name, err))
		}
	}
	optional(PhasesFile, func(p string) error {
		r.Phases, err = ReadPhases(p)
		return err
	})
	optional(AgentsFile, func(p string) error {
		r.Agents, err = ReadCSV(p)
		return err
	})
	optional(ScenariosFile, func(p string) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var s ScenarioReport
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		r.Scenarios = &s
		return nil
	})
	optional(SnapshotsDir, func(p string) error {
		r.Snapshots, err = ListSnapshots(p)
		return err
	})
	return r, nil
}

// ReadPhases reads a phases.csv.
func ReadPhases(path string) ([]Phase, error) {
	c, err := ReadCSV(path)
	if err != nil {
		return nil, err
	}
	var out []Phase
	for i := range c.Rows {
		var p Phase
		p.Seq, _ = c.Int(i, "seq")
		p.ElapsedMS, _ = c.Int(i, "elapsed_ms")
		p.SampleSeq, _ = c.Int(i, "sample_seq")
		p.Time, _ = time.Parse(time.RFC3339Nano, c.Get(i, "time"))
		p.Kind, p.Name, p.Detail = c.Get(i, "kind"), c.Get(i, "name"), c.Get(i, "detail")
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// Unit is a column's unit by meta.json, "" when unknown.
func (r *Run) Unit(col string) string {
	for _, c := range r.Meta.Columns {
		if c.Name == col && (c.File == SamplesFile || c.File == "") {
			return c.Unit
		}
	}
	return ""
}

// Status is how the run ended: meta.json's status, or "incomplete" when
// it says the run still runs, which a finished run never does.
func (r *Run) Status() string {
	if r.Meta.Status == StatusRunning {
		return "incomplete"
	}
	return r.Meta.Status
}
