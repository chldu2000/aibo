package memprof

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Probe adds columns to every sample. Read fills dst, one value per
// column, leaving "" for a value it could not get. Read runs on the
// sampler's goroutine, or on the one that marks a phase: it must be safe
// to call from any goroutine, and quick.
type Probe interface {
	Columns() []Column
	Read(dst []string)
}

// Table writes rows to a file of its own at every sample, as the Agents'
// processes do, one row each. Rows has the same constraints as Probe.Read.
type Table interface {
	File() string
	Columns() []Column
	Rows() [][]string
}

// Options configures Start.
type Options struct {
	Config
	Probes []Probe
	Tables []Table
	// Build is CurrentBuild when zero; a caller that knows the app's version
	// sets Build.Version.
	Build Build
	// Extra is recorded in meta.json as it is.
	Extra map[string]string
	// Buffer is how many samples may wait to be written (64 when zero).
	// A sample that finds it full is dropped and counted.
	Buffer int
	// OnError is told of the first sample dropped and the first write that
	// failed, from the sampler's goroutines. It must not block.
	OnError func(error)

	// For tests: the clock, and how files are created.
	now    func() time.Time
	create func(path string) (io.WriteCloser, error)
}

// The leading columns of every samples.csv row, and of every table's rows
// but "dropped".
var baseColumns = []Column{
	{Name: "run_id", Unit: UnitText},
	{Name: "seq", Unit: UnitCount},
	{Name: "time", Unit: UnitTime},
	{Name: "elapsed_ms", Unit: UnitMS},
}

// droppedColumn counts, in samples.csv, the samples dropped before the
// row.
var droppedColumn = Column{Name: "dropped", Unit: UnitCount}

// Sampler samples at an interval until Stop.
type Sampler struct {
	o     Options
	start time.Time

	sampleMu sync.Mutex // orders the samples
	seq      int64

	rows   chan batch
	quit   chan struct{}
	loop   sync.WaitGroup
	writer sync.WaitGroup
	files  []*csvFile // samples.csv, then the tables'

	phases *phaseLog

	dropped, written, failures atomic.Int64
	errMu                      sync.Mutex
	firstErr                   string
	toldDrop, toldWrite        bool

	metaMu   sync.Mutex
	meta     Meta
	stopOnce sync.Once
	stopErr  error
}

// batch is one sample: its samples.csv row, and each table's rows.
type batch struct {
	main      []string
	tableRows [][][]string
}

// ErrRunExists is returned when the directory has a run already: a run
// never overwrites another.
var ErrRunExists = errors.New("memprof: the directory has a run already")

// Start creates the run's files and starts sampling: one sample now, then
// one every interval.
func Start(o Options) (*Sampler, error) {
	if o.Interval < MinInterval || o.Interval > MaxInterval {
		return nil, fmt.Errorf("%w: %s", ErrBadInterval, o.Interval)
	}
	if o.RunID == "" {
		o.RunID = NewRunID(time.Now())
	}
	if o.Buffer <= 0 {
		o.Buffer = 64
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.create == nil {
		o.create = createExclusive
	}
	if o.Build == (Build{}) {
		o.Build = CurrentBuild()
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(o.Dir, MetaFile)); err == nil {
		return nil, fmt.Errorf("%w: %s", ErrRunExists, o.Dir)
	}
	s := &Sampler{o: o, start: o.now(), quit: make(chan struct{}), rows: make(chan batch, o.Buffer)}

	var columns []Column
	main := append(append([]Column(nil), baseColumns...), droppedColumn)
	for _, p := range o.Probes {
		main = append(main, p.Columns()...)
	}
	header := func(file string, cols []Column) ([]string, error) {
		h := make([]string, len(cols))
		for i, c := range cols {
			c.File = file
			columns = append(columns, c)
			h[i] = c.Name
		}
		f, err := openCSV(o.create, filepath.Join(o.Dir, file), h)
		if err != nil {
			return nil, err
		}
		s.files = append(s.files, f)
		return h, nil
	}
	if _, err := header(SamplesFile, main); err != nil {
		return nil, err
	}
	for _, t := range o.Tables {
		if _, err := header(t.File(), append(append([]Column(nil), baseColumns...), t.Columns()...)); err != nil {
			s.closeFiles()
			return nil, err
		}
	}
	var err error
	if s.phases, err = openPhases(o.Dir, o.RunID, o.create); err != nil {
		s.closeFiles()
		return nil, err
	}
	for _, c := range phaseColumns {
		c.File = PhasesFile
		columns = append(columns, c)
	}
	s.meta = Meta{FormatVersion: FormatVersion, RunID: o.RunID, PID: os.Getpid(), ProcessStart: processStart, Started: s.start,
		Status: StatusRunning, Build: o.Build, Platform: CurrentPlatform(), Columns: columns, Extra: maps.Clone(o.Extra),
		Sampling: SamplingConfig{IntervalMS: o.Interval.Milliseconds(), Buffer: o.Buffer}}
	if err := writeJSON(filepath.Join(o.Dir, MetaFile), s.meta); err != nil {
		s.phases.close()
		s.closeFiles()
		return nil, err
	}
	s.writer.Add(1)
	go s.write()
	s.sample()
	s.loop.Add(1)
	go s.run()
	return s, nil
}

// RunID is the run's ID.
func (s *Sampler) RunID() string { return s.o.RunID }

// Dir is the run's directory.
func (s *Sampler) Dir() string { return s.o.Dir }

// Meta is the run's meta.json as it stands.
func (s *Sampler) Meta() Meta {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	m := s.meta
	m.Samples, m.Dropped, m.WriteFailures = s.written.Load(), s.dropped.Load(), s.failures.Load()
	s.errMu.Lock()
	m.FirstError = s.firstErr
	s.errMu.Unlock()
	return m
}

func (s *Sampler) run() {
	defer s.loop.Done()
	t := time.NewTicker(s.o.Interval)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			s.sample()
		}
	}
}

// sample takes a sample and queues it to be written, returning its
// sequence number; a full queue drops it.
func (s *Sampler) sample() int64 {
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()
	return s.sampleLocked()
}

func (s *Sampler) sampleLocked() int64 {
	seq := s.seq
	s.seq++
	now := s.o.now()
	prefix := []string{s.o.RunID, strconv.FormatInt(seq, 10), now.UTC().Format(time.RFC3339Nano), strconv.FormatInt(now.Sub(processStart).Milliseconds(), 10)}
	row := append(append([]string(nil), prefix...), strconv.FormatInt(s.dropped.Load(), 10))
	for _, p := range s.o.Probes {
		vals := make([]string, len(p.Columns()))
		p.Read(vals)
		row = append(row, vals...)
	}
	b := batch{main: row}
	for _, t := range s.o.Tables {
		var rows [][]string
		for _, r := range t.Rows() {
			rows = append(rows, append(append([]string(nil), prefix...), r...))
		}
		b.tableRows = append(b.tableRows, rows)
	}
	select {
	case s.rows <- b:
	default:
		s.dropped.Add(1)
		s.report(&s.toldDrop, fmt.Errorf("memprof: sample %d dropped: %d samples wait to be written (the disk is slow)", seq, s.o.Buffer))
	}
	return seq
}

// write writes the queued samples until the queue closes.
func (s *Sampler) write() {
	defer s.writer.Done()
	for b := range s.rows {
		ok := s.files[0].write(b.main)
		for i, rows := range b.tableRows {
			for _, r := range rows {
				ok = s.files[i+1].write(r) && ok
			}
		}
		if ok {
			s.written.Add(1)
		} else {
			s.failures.Add(1)
			s.report(&s.toldWrite, fmt.Errorf("memprof: writing a sample: %w", s.fileErr()))
		}
	}
}

func (s *Sampler) fileErr() error {
	for _, f := range s.files {
		if f.err != nil {
			return f.err
		}
	}
	return errors.New("unknown error")
}

// report records err as the first error, and tells OnError once per kind.
func (s *Sampler) report(told *bool, err error) {
	s.errMu.Lock()
	if s.firstErr == "" {
		s.firstErr = err.Error()
	}
	tell := !*told
	*told = true
	s.errMu.Unlock()
	if tell && s.o.OnError != nil {
		s.o.OnError(err)
	}
}

// Stop takes a last sample, writes what waits, and closes the files,
// recording in meta.json how the run went. It returns the first write
// error, if any. Later calls do nothing.
func (s *Sampler) Stop() error {
	s.stopOnce.Do(func() {
		close(s.quit)
		s.loop.Wait()
		s.sampleMu.Lock()
		s.sampleLocked()
		close(s.rows)
		s.sampleMu.Unlock()
		s.writer.Wait()
		s.closeFiles()
		perr := s.phases.close()
		m := s.Meta()
		end := s.o.now()
		m.Ended = &end
		m.Status = StatusComplete
		if m.Dropped > 0 || m.WriteFailures > 0 || perr != nil {
			m.Status = StatusPartial
		}
		if perr != nil && m.FirstError == "" {
			m.FirstError = perr.Error()
		}
		s.metaMu.Lock()
		s.meta = m
		s.metaMu.Unlock()
		merr := writeJSON(filepath.Join(s.o.Dir, MetaFile), m)
		if m.FirstError != "" {
			s.stopErr = errors.New(m.FirstError)
		} else {
			s.stopErr = merr
		}
	})
	return s.stopErr
}

// csvFile is a CSV file written row by row, flushed after each so that a
// crash loses nothing written.
type csvFile struct {
	f   io.WriteCloser
	b   *bufio.Writer
	w   *csv.Writer
	err error
}

func openCSV(create func(string) (io.WriteCloser, error), path string, header []string) (*csvFile, error) {
	f, err := create(path)
	if err != nil {
		return nil, err
	}
	c := &csvFile{f: f, b: bufio.NewWriter(f)}
	c.w = csv.NewWriter(c.b)
	if !c.write(header) {
		f.Close()
		return nil, c.err
	}
	return c, nil
}

// write writes a row; once it fails it keeps the error but tries again
// with the next rows.
func (c *csvFile) write(row []string) bool {
	c.w.Write(row)
	c.w.Flush()
	err := c.w.Error()
	if err == nil {
		err = c.b.Flush()
	}
	if err != nil {
		c.err = err
		c.b.Reset(c.f)
		return false
	}
	return true
}

func (s *Sampler) closeFiles() {
	for _, f := range s.files {
		f.f.Close()
	}
}

// createExclusive creates a file that must not exist yet.
func createExclusive(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
}
