package memprof

import (
	"fmt"
	"strings"
)

// ScenarioSetVersion is the version of the scenarios and their data. It
// changes whenever what a scenario does, or the data it does it on,
// changes: runs of different versions are not compared.
const ScenarioSetVersion = "1"

// The scenarios, in the order they run.
const (
	ScenarioColdStart  = "cold-start"      // from the process's start to the window shown
	ScenarioIdle       = "idle"            // nothing happens for a while
	ScenarioLong       = "long-session"    // open a session with a long history
	ScenarioSequential = "sequential-open" // open several sessions one after another
	ScenarioSwitch     = "switch"          // switch between two sessions, again and again
	ScenarioStreaming  = "streaming"       // the fake Agent streams a long reply
	ScenarioReclaim    = "idle-reclaim"    // idle after it all, for the runtime to give memory back
)

// ScenarioNames are the scenarios in order.
var ScenarioNames = []string{ScenarioColdStart, ScenarioIdle, ScenarioLong, ScenarioSequential, ScenarioSwitch, ScenarioStreaming, ScenarioReclaim}

// The GC policies of a scenario run (ScenarioReport.GCPolicy).
const (
	// GCNone never forces a collection: what the app does by itself.
	GCNone = "none"
	// GCSnapshot collects before each scenario's closing snapshot, so that
	// the snapshots' in-use values are current.
	GCSnapshot = "snapshot"
)

// ScenarioParams fix the data and the work of the scenarios.
type ScenarioParams struct {
	// The long session's messages, and each message's text.
	LongMessages int `json:"long_messages"`
	MessageBytes int `json:"message_bytes"`
	// The sessions opened one after another, and their messages each.
	OpenSessions        int `json:"open_sessions"`
	OpenSessionMessages int `json:"open_session_messages"`
	// How many times the window switches between two sessions.
	Switches int `json:"switches"`
	// The fake Agent's reply: chunks of bytes, one every delay.
	StreamChunks     int `json:"stream_chunks"`
	StreamChunkBytes int `json:"stream_chunk_bytes"`
	StreamDelayMS    int `json:"stream_delay_ms"`
	// How long the idle scenarios last.
	IdleMS    int `json:"idle_ms"`
	ReclaimMS int `json:"reclaim_ms"`
	// How long a step may take before its scenario fails.
	TimeoutMS int `json:"timeout_ms"`
}

// DefaultScenarioParams are version 1's.
var DefaultScenarioParams = ScenarioParams{
	LongMessages: 2000, MessageBytes: 2048,
	OpenSessions: 8, OpenSessionMessages: 200,
	Switches:     20,
	StreamChunks: 400, StreamChunkBytes: 512, StreamDelayMS: 5,
	IdleMS: 10_000, ReclaimMS: 30_000,
	TimeoutMS: 60_000,
}

// The scenario results' statuses.
const (
	ScenarioPassed  = "passed"
	ScenarioFailed  = "failed"
	ScenarioSkipped = "skipped" // an earlier one failed, or the run stopped
)

// ScenarioResult is how a scenario went. StartSample and EndSample are
// the samples taken with its start and end phases.
type ScenarioResult struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	StartSample int64  `json:"start_sample"`
	EndSample   int64  `json:"end_sample"`
	StartMS     int64  `json:"start_ms"`
	EndMS       int64  `json:"end_ms"`
	// Steps is how many operations it did; Snapshot the heap snapshot it
	// ended with, if any.
	Steps    int    `json:"steps"`
	Snapshot string `json:"snapshot,omitempty"`
}

// ScenarioReport is a run's scenarios.json.
type ScenarioReport struct {
	Version  string           `json:"version"`
	Params   ScenarioParams   `json:"params"`
	GCPolicy string           `json:"gc_policy"`
	Results  []ScenarioResult `json:"results"`
	// Complete is set once every scenario ran (passed or failed).
	Complete bool `json:"complete"`
}

// Result is a scenario's result; ok is false when it did not run.
func (r *ScenarioReport) Result(name string) (ScenarioResult, bool) {
	for _, x := range r.Results {
		if x.Name == name {
			return x, true
		}
	}
	return ScenarioResult{}, false
}

// The fixed data of the scenarios: one workspace, the long session, the
// sessions opened in turn (the first two are those switched between), and
// the session the fake Agent streams in. Their IDs never change.
const (
	SeedWorkspaceID = "w_memprof"
	SeedLongID      = "s_memprof_long"
	SeedStreamID    = "s_memprof_stream"
	// SeedAgent is the Agent kind of the sessions: the fake Agent.
	SeedAgent = "fake"
)

// SeedSession is a session of the fixed data.
type SeedSession struct {
	ID       string
	Title    string
	Messages int
}

// SeedSessions are the sessions to create, in order.
func SeedSessions(p ScenarioParams) []SeedSession {
	out := []SeedSession{{ID: SeedLongID, Title: "memprof long", Messages: p.LongMessages}}
	for i := range p.OpenSessions {
		out = append(out, SeedSession{ID: SeedOpenID(i), Title: fmt.Sprintf("memprof open %02d", i), Messages: p.OpenSessionMessages})
	}
	return append(out, SeedSession{ID: SeedStreamID, Title: "memprof stream"})
}

// SeedOpenID is the ID of the i-th session opened in turn.
func SeedOpenID(i int) string { return fmt.Sprintf("s_memprof_open_%02d", i) }

// SeedText is the text of a seeded message: n bytes of ASCII, different
// for every message, the same in every run.
func SeedText(session string, i, n int) string {
	head := fmt.Sprintf("%s #%d: ", session, i)
	const filler = "The quick brown fox jumps over the lazy dog. "
	var b strings.Builder
	b.Grow(n)
	b.WriteString(head)
	for b.Len() < n {
		b.WriteString(filler)
	}
	return b.String()[:n]
}
