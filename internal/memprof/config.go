// Package memprof records how much memory aibo uses over time, for the
// developers: the Go runtime's view, the operating system's view of the
// process and of the Agents it started, and the workbench's own counts. It
// also captures and compares heap snapshots, draws an offline report, and
// compares a run against a baseline. See docs/memory-profiling.md.
//
// Nothing here runs unless a developer turns it on (ConfigFromEnv): a normal
// launch starts no goroutine, writes no file and opens no listener.
package memprof

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The environment variables that turn sampling on and configure it.
const (
	// EnvDir is the directory a run writes to. Sampling is off when unset.
	EnvDir = "AIBO_MEMPROF_DIR"
	// EnvInterval is the time between samples, a Go duration ("5s",
	// "500ms"); DefaultInterval when unset.
	EnvInterval = "AIBO_MEMPROF_INTERVAL"
	// EnvRun is the run's ID; a new one when unset.
	EnvRun = "AIBO_MEMPROF_RUN"
)

// FormatVersion is the version of the files a run writes (meta.json says
// it). It changes when a column changes meaning or goes away; new columns
// do not change it, as readers look columns up by name.
const FormatVersion = 1

// The bounds and default of the sampling interval.
const (
	DefaultInterval = 5 * time.Second
	MinInterval     = 100 * time.Millisecond
	MaxInterval     = time.Hour
)

// ErrBadInterval is returned for an interval out of bounds or not a
// duration.
var ErrBadInterval = errors.New("memprof: bad sampling interval")

// Config is how a run samples.
type Config struct {
	Dir      string
	Interval time.Duration
	RunID    string
}

// ConfigFromEnv reads the configuration from the environment (getenv,
// os.Getenv when nil). on is false, and the configuration empty, when
// sampling is off.
func ConfigFromEnv(getenv func(string) string) (c Config, on bool, err error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	dir := getenv(EnvDir)
	if dir == "" {
		return Config{}, false, nil
	}
	c.Dir, err = filepath.Abs(dir)
	if err != nil {
		return Config{}, true, err
	}
	c.Interval, err = ParseInterval(getenv(EnvInterval))
	if err != nil {
		return Config{}, true, err
	}
	c.RunID = getenv(EnvRun)
	if c.RunID == "" {
		c.RunID = NewRunID(time.Now())
	}
	return c, true, nil
}

// ParseInterval reads an interval as a Go duration; "" is DefaultInterval.
func ParseInterval(s string) (time.Duration, error) {
	if s == "" {
		return DefaultInterval, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %q is not a duration such as 5s or 500ms (%s)", ErrBadInterval, s, EnvInterval)
	}
	if d < MinInterval || d > MaxInterval {
		return 0, fmt.Errorf("%w: %s is outside %s to %s (%s)", ErrBadInterval, d, MinInterval, MaxInterval, EnvInterval)
	}
	return d, nil
}

// NewRunID names a run by when it started, with a random suffix so that
// two runs started in the same second differ.
func NewRunID(t time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// processStart is about when the process started: the package's
// initialization runs before main.
var processStart = time.Now()

// ProcessStart is about when the process started, the zero of the
// elapsed_ms columns.
func ProcessStart() time.Time { return processStart }
