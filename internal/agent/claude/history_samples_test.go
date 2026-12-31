package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The samples in testdata/history are made up, none is cut from a real
// record. cases.json says what a reader of Claude Code's records has to make
// of each. A message's UUID is "u" and the number of its line.
//
// The SDK named in cases.json has read every sample, each in a directory of its
// own and with its cwd replaced by one that exists: listed and sdkOrder are
// what it did (.scratch/import-agent-sessions/issues/02-claude-fixtures.md).
// The verdict is aibo's, which refuses damaged records the SDK makes do with.

type historyCase struct {
	Name string `json:"name"`
	Note string `json:"note"`
	// Verdict is import, defer, refuse or unlisted; Reason says why not import.
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	// Listed tells whether the SDK lists the session, SDKOrder which messages
	// it returned.
	Listed   bool     `json:"listed"`
	SDKOrder []string `json:"sdkOrder"`
	// ParentChain is what following parentUuid alone gives, where that is not
	// SDKOrder.
	ParentChain []string `json:"parentChain"`
	Want        []string `json:"want"`
	// Summary is the message in Want that a compaction wrote.
	Summary string `json:"summary"`
	// Omit says why a message is not in Want.
	Omit map[string]string `json:"omit"`

	records []historyRecord
	raw     [][]byte
}

type historyRecord struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	Parent    string `json:"parentUuid"`
	Sidechain bool   `json:"isSidechain"`
	Meta      bool   `json:"isMeta"`
	Summary   bool   `json:"isCompactSummary"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (r historyRecord) isMessage() bool { return r.Type == "user" || r.Type == "assistant" }

// tools are the calls the record makes and those it answers.
func (r historyRecord) tools() (calls, results []string) {
	var blocks []struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return nil, nil // plain text
	}
	for _, b := range blocks {
		switch b.Type {
		case "tool_use":
			calls = append(calls, b.ID)
		case "tool_result":
			results = append(results, b.ToolUseID)
		}
	}
	return calls, results
}

// matches tells whether a reader's messages are the ones wanted, in order.
func (c historyCase) matches(got []string) bool { return slices.Equal(got, c.Want) }

// parentChain follows parentUuid back from the last message that is not a
// sidechain's. That is not enough to read a record: see the cases.
func (c historyCase) parentChain() []string {
	byID := map[string]historyRecord{}
	at := ""
	for _, r := range c.records {
		if r.UUID != "" {
			byID[r.UUID] = r
		}
		if r.isMessage() && !r.Sidechain {
			at = r.UUID
		}
	}
	var ids []string
	for seen := map[string]bool{}; at != "" && !seen[at]; at = byID[at].Parent {
		seen[at] = true
		if byID[at].isMessage() {
			ids = append(ids, at)
		}
	}
	slices.Reverse(ids)
	return ids
}

func historyCases(t *testing.T) []historyCase {
	t.Helper()
	b, err := os.ReadFile("testdata/history/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		CLI   string        `json:"cli"`
		SDK   string        `json:"sdk"`
		Cases []historyCase `json:"cases"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		t.Fatal(err)
	}
	if file.CLI == "" || file.SDK == "" {
		t.Error("cases.json does not name the versions")
	}
	for i := range file.Cases {
		c := &file.Cases[i]
		b, err := os.ReadFile(filepath.Join("testdata", "history", c.Name+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		c.raw = bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n"))
		for n, line := range c.raw {
			var r historyRecord
			if err := json.Unmarshal(line, &r); err != nil {
				if c.Verdict == "defer" && n == len(c.raw)-1 {
					continue
				}
				t.Fatalf("%s:%d: %v", c.Name, n+1, err)
			}
			if r.UUID != "" && r.UUID != fmt.Sprintf("u%d", n+1) {
				t.Errorf("%s:%d: UUID is %q", c.Name, n+1, r.UUID)
			}
			c.records = append(c.records, r)
		}
	}
	return file.Cases
}

// Every sample is described, and every message in it accounted for: one that
// is to be left out has its reason written down.
func TestHistorySamples(t *testing.T) {
	cases := historyCases(t)
	var names []string
	for _, c := range cases {
		names = append(names, c.Name)
		t.Run(c.Name, func(t *testing.T) {
			if c.SDKOrder == nil {
				t.Error("what the SDK returned is not recorded")
			}
			for _, id := range c.SDKOrder {
				if !slices.ContainsFunc(c.records, func(r historyRecord) bool { return r.isMessage() && r.UUID == id }) {
					t.Errorf("the SDK returned %s, which is not a message in the file", id)
				}
			}
			if c.Listed == (c.Verdict == "unlisted") {
				t.Errorf("listed = %v, but the verdict is %s", c.Listed, c.Verdict)
			}
			chain := c.SDKOrder
			if c.ParentChain != nil {
				chain = c.ParentChain
				if slices.Equal(chain, c.SDKOrder) {
					t.Error("parentChain only repeats sdkOrder")
				}
			}
			if got := c.parentChain(); !slices.Equal(got, chain) {
				t.Errorf("parent chain = %v, want %v", got, chain)
			}
			switch c.Verdict {
			case "import":
				checkHistoryImport(t, c)
			case "defer", "refuse", "unlisted":
				if c.Reason == "" || c.Want != nil || c.Omit != nil {
					t.Error("what is not imported has a reason, and no messages")
				}
			default:
				t.Errorf("verdict = %q", c.Verdict)
			}
		})
	}
	files, err := filepath.Glob("testdata/history/*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if name := strings.TrimSuffix(filepath.Base(f), ".jsonl"); !slices.Contains(names, name) {
			t.Errorf("%s is not in cases.json", name)
		}
	}
}

func checkHistoryImport(t *testing.T, c historyCase) {
	t.Helper()
	records := map[string]historyRecord{}
	for _, r := range c.records {
		if !r.isMessage() {
			continue
		}
		records[r.UUID] = r
		why, omitted := c.Omit[r.UUID]
		if omitted == slices.Contains(c.Want, r.UUID) {
			t.Errorf("%s has to be either wanted or omitted", r.UUID)
		}
		if r.Sidechain != (why == "sidechain") || r.Meta != (why == "meta") {
			t.Errorf("%s is omitted as %q", r.UUID, why)
		}
		if r.Summary != (r.UUID == c.Summary) {
			t.Errorf("%s: a summary has to be told from the user's words", r.UUID)
		}
	}
	called, answered := map[string]bool{}, map[string]bool{}
	for _, id := range c.Want {
		r, ok := records[id]
		if !ok {
			t.Errorf("%s is wanted, but not in the file", id)
			continue
		}
		calls, results := r.tools()
		for _, call := range calls {
			called[call] = true
		}
		for _, call := range results {
			if !called[call] || answered[call] {
				t.Errorf("%s does not answer one call before it", id)
			}
			answered[call] = true
		}
	}
	for id := range c.Omit {
		if _, ok := records[id]; !ok {
			t.Errorf("%s is omitted, but not in the file", id)
		}
	}
	if !c.matches(c.SDKOrder) {
		t.Errorf("want %v, but the SDK returned %v", c.Want, c.SDKOrder)
	}
}

// Rules that would paper over the differences are each caught by a sample.
func TestHistorySamplesRuleOutShortcuts(t *testing.T) {
	inFileOrder := func(c historyCase, keep func(historyRecord) bool) (ids []string) {
		for _, r := range c.records {
			if r.isMessage() && !r.Sidechain && keep(r) {
				ids = append(ids, r.UUID)
			}
		}
		return ids
	}
	shortcuts := map[string]struct {
		sample string
		read   func(historyCase) []string
	}{
		"parentUuid alone": {"parallel-tools", historyCase.parentChain},
		"the chain and every tool": {"abandoned-tools", func(c historyCase) []string {
			chain := c.parentChain()
			return inFileOrder(c, func(r historyRecord) bool {
				calls, results := r.tools()
				return slices.Contains(chain, r.UUID) || len(calls)+len(results) > 0
			})
		}},
		"everything in file order": {"preserved-segment", func(c historyCase) []string {
			return inFileOrder(c, func(historyRecord) bool { return true })
		}},
		"results in file order": {"tool-order", func(c historyCase) []string {
			return inFileOrder(c, func(historyRecord) bool { return true })
		}},
		"meta messages kept": {"meta", historyCase.parentChain},
	}
	cases := historyCases(t)
	for name, s := range shortcuts {
		i := slices.IndexFunc(cases, func(c historyCase) bool { return c.Name == s.sample })
		if i < 0 {
			t.Errorf("%s: no sample %s", name, s.sample)
			continue
		}
		if got := s.read(cases[i]); cases[i].matches(got) {
			t.Errorf("%s passes for %s: %v", name, s.sample, got)
		}
	}
}

// historyValue is all a string in a sample may be, so that nothing real can
// get in: an ID made up here, a word of the format, or text that says it is
// synthetic.
var historyValue = regexp.MustCompile(`^(?:[umt]\d{1,2}` +
	`|00000000-0000-4000-8000-000000000001` +
	`|/synthetic/workspace` +
	`|2000-01-01T00:00:\d\d\.000Z` +
	`|synthetic(?: [a-z0-9]+)*` +
	`|user|assistant|system|text|tool_use|tool_result|Read` +
	`|compact_boundary|auto|queue-operation|enqueue|dequeue)$`)

func TestHistorySamplesAreSynthetic(t *testing.T) {
	var check func(where string, v any)
	check = func(where string, v any) {
		switch v := v.(type) {
		case string:
			if !historyValue.MatchString(v) {
				t.Errorf("%s: %q does not look made up", where, v)
			}
		case []any:
			for _, e := range v {
				check(where, e)
			}
		case map[string]any:
			for k, e := range v {
				check(where+"."+k, e)
			}
		}
	}
	for _, c := range historyCases(t) {
		for n, line := range c.raw {
			if c.Verdict == "defer" && n == len(c.raw)-1 {
				line = append(slices.Clone(line), '}') // all the unfinished line lacks
			}
			var v any
			if err := json.Unmarshal(line, &v); err != nil {
				t.Errorf("%s:%d: %v", c.Name, n+1, err)
				continue
			}
			check(fmt.Sprintf("%s:%d", c.Name, n+1), v)
		}
	}
}
