package memprof

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"
)

// The files of a run directory.
const (
	MetaFile      = "meta.json"
	SamplesFile   = "samples.csv"
	PhasesFile    = "phases.csv"
	AgentsFile    = "agents.csv"
	ScenariosFile = "scenarios.json"
	SnapshotsDir  = "snapshots"
	EndpointFile  = "endpoint.json"
)

// The statuses of a run (Meta.Status).
const (
	StatusRunning  = "running"  // still sampling, or the process died
	StatusComplete = "complete" // stopped normally, every sample written
	StatusPartial  = "partial"  // stopped normally, some samples lost
)

// Build identifies the program a run sampled.
type Build struct {
	// Version is the app's version when the caller knows it.
	Version  string `json:"version,omitempty"`
	Module   string `json:"module,omitempty"`
	Revision string `json:"revision,omitempty"`
	Time     string `json:"time,omitempty"`
	Modified bool   `json:"modified,omitempty"`
	Go       string `json:"go"`
	Tags     string `json:"tags,omitempty"`
}

// Label is how reports name the build: the version, else the revision.
func (b Build) Label() string {
	l := b.Version
	if l == "" && b.Revision != "" {
		l = b.Revision
		if len(l) > 12 {
			l = l[:12]
		}
	}
	if l == "" {
		l = b.Module
	}
	if b.Modified {
		l += "+dirty"
	}
	return l
}

// CurrentBuild describes this program, from its build information.
func CurrentBuild() Build {
	b := Build{Go: runtime.Version()}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return b
	}
	b.Module = info.Main.Path + "@" + info.Main.Version
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			b.Revision = s.Value
		case "vcs.time":
			b.Time = s.Value
		case "vcs.modified":
			b.Modified = s.Value == "true"
		case "-tags":
			b.Tags = s.Value
		}
	}
	return b
}

// Platform is where a run sampled.
type Platform struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	CPUs int    `json:"cpus"`
}

// CurrentPlatform describes this machine.
func CurrentPlatform() Platform {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
}

// Column is a column of a CSV file. Unit is "bytes", "count", "id" (a
// process ID) or "text"; values are integers unless the unit is text, and
// a missing value is empty.
type Column struct {
	Name string `json:"name"`
	Unit string `json:"unit"`
	File string `json:"file"`
}

// The units of columns.
const (
	UnitBytes = "bytes"
	UnitCount = "count"
	UnitID    = "id"
	UnitText  = "text"
	UnitTime  = "time"
	UnitMS    = "ms"
)

// SamplingConfig is how a run sampled, which comparisons check.
type SamplingConfig struct {
	IntervalMS int64 `json:"interval_ms"`
	// GCBeforeSample is always false: a sample never forces a collection,
	// which would change what it measures.
	GCBeforeSample bool `json:"gc_before_sample"`
	Buffer         int  `json:"buffer"`
}

// Meta is a run's meta.json: what it sampled, how, and how it ended.
type Meta struct {
	FormatVersion int            `json:"format_version"`
	RunID         string         `json:"run_id"`
	PID           int            `json:"pid"`
	ProcessStart  time.Time      `json:"process_start"`
	Started       time.Time      `json:"started"`
	Ended         *time.Time     `json:"ended,omitempty"`
	Status        string         `json:"status"`
	Build         Build          `json:"build"`
	Platform      Platform       `json:"platform"`
	Sampling      SamplingConfig `json:"sampling"`
	Columns       []Column       `json:"columns"`
	// Extra is free-form configuration a caller records (the scenario set,
	// the GC policy).
	Extra map[string]string `json:"extra,omitempty"`
	// The counters of the run, final once it stopped.
	Samples       int64  `json:"samples"`
	Dropped       int64  `json:"dropped"`
	WriteFailures int64  `json:"write_failures"`
	FirstError    string `json:"first_error,omitempty"`
}

// ReadMeta reads a run directory's meta.json.
func ReadMeta(dir string) (Meta, error) {
	var m Meta
	b, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// writeJSON writes v to path through a temporary file, so that a reader
// never sees half of it.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
