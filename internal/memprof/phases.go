package memprof

import (
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The kinds of phase records.
const (
	PhaseMark     = "mark"     // a moment the developer named
	PhaseStart    = "start"    // a stage (a scenario) began
	PhaseEnd      = "end"      // it ended as it should
	PhaseFail     = "fail"     // it ended failing; Detail says why
	PhaseSnapshot = "snapshot" // a heap snapshot was written; Detail is its file
)

// Phase is a record of phases.csv.
type Phase struct {
	Seq       int64
	Time      time.Time
	ElapsedMS int64
	// SampleSeq is the sample taken with the record, which samples.csv
	// has under the same seq.
	SampleSeq int64
	Kind      string
	Name      string
	Detail    string
}

var phaseColumns = []Column{
	{Name: "run_id", Unit: UnitText},
	{Name: "seq", Unit: UnitCount},
	{Name: "time", Unit: UnitTime},
	{Name: "elapsed_ms", Unit: UnitMS},
	{Name: "sample_seq", Unit: UnitCount},
	{Name: "kind", Unit: UnitText},
	{Name: "name", Unit: UnitText},
	{Name: "detail", Unit: UnitText},
}

// ErrStopped is returned when marking a phase after Stop.
var ErrStopped = errors.New("memprof: the sampler has stopped")

// ErrBadPhase is returned for a phase without a name, or of an unknown
// kind.
var ErrBadPhase = errors.New("memprof: a phase needs a known kind and a name")

type phaseLog struct {
	mu     sync.Mutex
	runID  string
	f      *csvFile
	seq    int64
	closed bool
	err    error
}

func openPhases(dir, runID string, create func(string) (io.WriteCloser, error)) (*phaseLog, error) {
	h := make([]string, len(phaseColumns))
	for i, c := range phaseColumns {
		h[i] = c.Name
	}
	f, err := openCSV(create, filepath.Join(dir, PhasesFile), h)
	if err != nil {
		return nil, err
	}
	return &phaseLog{runID: runID, f: f}, nil
}

func (l *phaseLog) close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.closed = true
		l.f.f.Close()
	}
	return l.err
}

// Mark records a phase, with a sample taken at the same moment so that
// the phase has values of its own. Names are kept as they are: the report
// escapes them.
func (s *Sampler) Mark(kind, name, detail string) (Phase, error) {
	switch kind {
	case PhaseMark, PhaseStart, PhaseEnd, PhaseFail, PhaseSnapshot:
	default:
		return Phase{}, ErrBadPhase
	}
	if strings.TrimSpace(name) == "" {
		return Phase{}, ErrBadPhase
	}
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()
	select {
	case <-s.quit:
		return Phase{}, ErrStopped
	default:
	}
	l := s.phases
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return Phase{}, ErrStopped
	}
	sample := s.sampleLocked()
	now := s.o.now()
	p := Phase{Seq: l.seq, Time: now, ElapsedMS: now.Sub(processStart).Milliseconds(), SampleSeq: sample, Kind: kind, Name: name, Detail: detail}
	l.seq++
	row := []string{l.runID, strconv.FormatInt(p.Seq, 10), now.UTC().Format(time.RFC3339Nano), strconv.FormatInt(p.ElapsedMS, 10),
		strconv.FormatInt(sample, 10), kind, name, detail}
	if !l.f.write(row) {
		l.err = l.f.err
		return p, l.f.err
	}
	return p, nil
}
