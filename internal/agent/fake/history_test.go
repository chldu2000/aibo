package fake_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
)

const workspace = "/work"

var (
	_ agent.HistoryProvider = (*fake.Agent)(nil)

	ref  = agent.HistoryRef{ID: "n1", Workspace: workspace}
	user = agent.HistoryItem{Kind: agent.HistoryUser, NativeID: "u1", StableID: true, Text: "list the files"}
	call = agent.HistoryItem{Kind: agent.HistoryToolCall, NativeID: "c1", Call: &agent.HistoryCall{ToolID: "t1", Name: "ls"}}
	done = agent.HistoryItem{Kind: agent.HistoryToolResult, NativeID: "r1", Result: &agent.HistoryOutcome{ToolID: "t1", Output: "a.go"}}
	said = agent.HistoryItem{Kind: agent.HistoryReply, NativeID: "a1", Text: "one file"}
	lost = agent.HistoryItem{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapCompacted}}
)

// newAgent is a fake whose turns must not run: reading sends no prompt.
func newAgent(t *testing.T, h fake.History) *fake.Agent {
	a := fake.New(func(context.Context, agent.StartOptions, agent.Turn, func(agent.Event)) {
		t.Error("a turn ran")
	})
	a.SetHistory(h)
	return a
}

func session(id string) agent.HistorySession {
	return agent.HistorySession{ID: id, Source: agent.HistorySource{Agent: fake.Kind}, Workspace: workspace}
}

func result(id string) agent.HistoryResult {
	return agent.HistoryResult{Session: session(id), Version: "v1"}
}

// readAll reads ref, and returns the batches' items also when it fails.
func readAll(ctx context.Context, a *fake.Agent) (items []agent.HistoryItem, res agent.HistoryResult, err error) {
	res, err = a.ReadHistory(ctx, ref, func(batch []agent.HistoryItem) error {
		items = append(items, batch...)
		return nil
	})
	return items, res, err
}

// noTraces checks that nothing is left open, and that no native session was
// started, which alone could take a prompt, the MCP server or an answer.
func noTraces(t *testing.T, a *fake.Agent) {
	t.Helper()
	if n := a.OpenHistories(); n != 0 {
		t.Errorf("%d histories left open", n)
	}
	if s := a.Starts(); len(s) != 0 {
		t.Errorf("native sessions started: %+v", s)
	}
	select {
	case d := <-a.Decisions():
		t.Errorf("a permission was answered: %+v", d)
	default:
	}
}

// An Agent that knows nothing of histories is told apart, and starts.
func TestAgentWithoutHistoryStarts(t *testing.T) {
	plain := struct{ agent.Agent }{newAgent(t, fake.History{})}
	if _, ok := agent.HistoryOf(plain); ok {
		t.Fatal("a provider without the methods")
	}
	s, err := plain.Start(t.Context(), agent.StartOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryReadOnlySource(t *testing.T) {
	a := newAgent(t, fake.History{
		Support: agent.HistorySupport{List: true, Read: true},
		Pages:   []fake.HistoryPage{{Sessions: []agent.HistorySession{session("n1")}}},
		Reads: map[string]fake.HistoryRead{"n1": {
			Batches: [][]agent.HistoryItem{{user, call}, {done, said}},
			Result:  result("n1"),
		}},
	})
	p, ok := agent.HistoryOf(a)
	if !ok {
		t.Fatal("the fake is no provider")
	}
	in, err := p.HistorySupport(t.Context(), workspace)
	if err != nil || !in.Read || in.Resume {
		t.Fatalf("support = %+v, %v", in, err)
	}
	page, err := p.ListHistory(t.Context(), agent.HistoryQuery{Workspace: workspace})
	if err != nil || len(page.Sessions) != 1 || page.Next != "" {
		t.Fatalf("page = %+v, %v", page, err)
	}
	items, res, err := readAll(t.Context(), a)
	if err != nil || res != result("n1") {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if want := []agent.HistoryItem{user, call, done, said}; !reflect.DeepEqual(items, want) {
		t.Errorf("items = %+v", items)
	}
	if got := a.HistoryReads(); len(got) != 1 || got[0] != ref {
		t.Errorf("reads = %+v", got)
	}
	noTraces(t, a)
}

// What a reader does to its items, no other reading sees, neither one at the
// same time nor a later one.
func TestHistoryReadingsAreIsolated(t *testing.T) {
	batch := func() []agent.HistoryItem {
		code := 1
		return []agent.HistoryItem{
			{
				Kind:        agent.HistoryReply,
				Text:        "text",
				Attachments: []agent.HistoryAttachment{{Name: "a.png"}},
				Plan:        []agent.PlanItem{{Text: "step"}},
			},
			{Kind: agent.HistoryToolCall, Call: &agent.HistoryCall{
				ToolID: "t1", Input: []byte(`{"a":1}`), Changes: []agent.FileChange{{Path: "a.go"}},
			}},
			{Kind: agent.HistoryToolResult, Result: &agent.HistoryOutcome{
				ToolID: "t1", ExitCode: &code, Changes: []agent.FileChange{{Path: "a.go"}},
			}},
			{Kind: agent.HistoryMissing, Gap: &agent.HistoryGap{Kind: agent.HistoryGapUnknown, Native: "x"}},
		}
	}
	a := newAgent(t, fake.History{
		Support: agent.HistorySupport{Read: true},
		Reads:   map[string]fake.HistoryRead{"n1": {Batches: [][]agent.HistoryItem{batch()}, Result: result("n1")}},
	})
	read := func() {
		res, err := a.ReadHistory(t.Context(), ref, func(items []agent.HistoryItem) error {
			if !reflect.DeepEqual(items, batch()) {
				t.Errorf("items changed by another reading: %+v", items)
				return nil
			}
			items[0].Attachments[0].Name = "changed"
			items[0].Plan[0].Text = "changed"
			items[1].Call.Name = "changed"
			items[1].Call.Input[0] = '!'
			items[1].Call.Changes[0].Path = "changed"
			items[2].Result.Output = "changed"
			*items[2].Result.ExitCode = 2
			items[2].Result.Changes[0].Path = "changed"
			items[3].Gap.Native = "changed"
			items[0].Text = "changed"
			return nil
		})
		if err != nil || res != result("n1") {
			t.Errorf("result = %+v, %v", res, err)
		}
	}
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(read)
	}
	readers.Wait()
	read()
	noTraces(t, a)
}

func TestHistoryByIDOnly(t *testing.T) {
	a := newAgent(t, fake.History{
		Support: agent.HistorySupport{Read: true, Resume: true},
		Reads:   map[string]fake.HistoryRead{"n1": {Batches: [][]agent.HistoryItem{{user}}, Result: result("n1")}},
	})
	if _, err := a.ListHistory(t.Context(), agent.HistoryQuery{Workspace: workspace}); !errors.Is(err, agent.ErrHistoryUnsupported) {
		t.Errorf("list: %v", err)
	}
	if items, _, err := readAll(t.Context(), a); err != nil || len(items) != 1 {
		t.Errorf("read %d items, %v", len(items), err)
	}
	_, err := a.ReadHistory(t.Context(), agent.HistoryRef{ID: "other", Workspace: workspace}, nil)
	if !errors.Is(err, agent.ErrHistoryNotFound) {
		t.Errorf("another ID: %v", err)
	}
	noTraces(t, a)
}

// A history with nothing to read fails; one missing a part says where.
func TestHistoryMissingContent(t *testing.T) {
	h := fake.History{Support: agent.HistorySupport{Read: true}}
	h.Reads = map[string]fake.HistoryRead{"n1": {Err: agent.ErrHistoryEmpty}}
	a := newAgent(t, h)
	if _, _, err := readAll(t.Context(), a); !errors.Is(err, agent.ErrHistoryEmpty) {
		t.Errorf("empty: %v", err)
	}
	h.Reads = map[string]fake.HistoryRead{"n1": {Batches: [][]agent.HistoryItem{{lost, said}}, Result: result("n1")}}
	a.SetHistory(h)
	items, _, err := readAll(t.Context(), a)
	if err != nil || len(items) != 2 || items[0].Gap == nil || items[0].Gap.Kind != agent.HistoryGapCompacted {
		t.Errorf("items = %+v, %v", items, err)
	}
	noTraces(t, a)
}

func TestHistorySignedOut(t *testing.T) {
	a := newAgent(t, fake.History{
		Support:    agent.HistorySupport{List: true, Read: true},
		SupportErr: agent.ErrNotLoggedIn,
		Pages:      []fake.HistoryPage{{Err: agent.ErrNotLoggedIn}},
		Reads:      map[string]fake.HistoryRead{"n1": {Err: agent.ErrNotLoggedIn}},
	})
	_, supportErr := a.HistorySupport(t.Context(), workspace)
	_, listErr := a.ListHistory(t.Context(), agent.HistoryQuery{Workspace: workspace})
	_, _, readErr := readAll(t.Context(), a)
	for what, err := range map[string]error{"support": supportErr, "list": listErr, "read": readErr} {
		if !errors.Is(err, agent.ErrNotLoggedIn) {
			t.Errorf("%s: %v", what, err)
		}
	}
	noTraces(t, a)
}

// A page that fails can be asked for again with the same cursor; one whose
// sessions are all left out is not the last.
func TestHistoryPaging(t *testing.T) {
	archived := session("old")
	archived.Archived = true
	h := fake.History{
		Support: agent.HistorySupport{List: true, Archived: true},
		Pages: []fake.HistoryPage{
			{Sessions: []agent.HistorySession{archived}},
			{Err: agent.ErrHistoryInterrupted},
		},
	}
	a := newAgent(t, h)
	q := agent.HistoryQuery{Workspace: workspace}
	first, err := a.ListHistory(t.Context(), q)
	if err != nil || len(first.Sessions) != 0 || first.Next == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	q.Cursor = first.Next
	if _, err := a.ListHistory(t.Context(), q); !errors.Is(err, agent.ErrHistoryInterrupted) {
		t.Fatalf("second page: %v", err)
	}
	h.Pages = []fake.HistoryPage{h.Pages[0], {Sessions: []agent.HistorySession{session("n1")}}}
	a.SetHistory(h)
	second, err := a.ListHistory(t.Context(), q)
	if err != nil || len(second.Sessions) != 1 || second.Next != "" {
		t.Fatalf("second page again = %+v, %v", second, err)
	}
	all, err := a.ListHistory(t.Context(), agent.HistoryQuery{Workspace: workspace, Archived: true})
	if err != nil || len(all.Sessions) != 1 {
		t.Errorf("with archived = %+v, %v", all, err)
	}
	if n := len(a.HistoryLists()); n != 4 {
		t.Errorf("%d lists", n)
	}
	noTraces(t, a)
}

// A reading that breaks off, or in which the Agent asks for a permission,
// gives batches but no result.
func TestHistoryReadBreaksOff(t *testing.T) {
	for _, why := range []error{agent.ErrHistoryInterrupted, agent.ErrHistoryUnsafe} {
		a := newAgent(t, fake.History{
			Support: agent.HistorySupport{Read: true},
			Reads:   map[string]fake.HistoryRead{"n1": {Batches: [][]agent.HistoryItem{{user}}, Err: why, Result: result("n1")}},
		})
		items, res, err := readAll(t.Context(), a)
		if !errors.Is(err, why) || res != (agent.HistoryResult{}) || len(items) != 1 {
			t.Errorf("%v: %d items, %+v, %v", why, len(items), res, err)
		}
		noTraces(t, a)
	}
}

func TestHistoryStopsReading(t *testing.T) {
	script := fake.History{
		Support: agent.HistorySupport{List: true, Read: true},
		Pages:   []fake.HistoryPage{{Sessions: []agent.HistorySession{session("n1")}}},
		Reads:   map[string]fake.HistoryRead{"n1": {Batches: [][]agent.HistoryItem{{user}, {said}}, Result: result("n1")}},
	}
	t.Run("by the reader", func(t *testing.T) {
		a := newAgent(t, script)
		enough := errors.New("enough")
		batches := 0
		_, err := a.ReadHistory(t.Context(), ref, func([]agent.HistoryItem) error {
			batches++
			if a.OpenHistories() != 1 {
				t.Error("not open while reading")
			}
			return enough
		})
		if err != enough || batches != 1 {
			t.Errorf("%d batches, %v", batches, err)
		}
		noTraces(t, a)
	})
	t.Run("canceled between batches", func(t *testing.T) {
		a := newAgent(t, script)
		ctx, cancel := context.WithCancel(t.Context())
		batches := 0
		_, err := a.ReadHistory(ctx, ref, func([]agent.HistoryItem) error {
			batches++
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) || batches != 1 {
			t.Errorf("%d batches, %v", batches, err)
		}
		noTraces(t, a)
	})
	// Canceled while the source does not answer.
	for what, ask := range map[string]func(context.Context, *fake.Agent) error{
		"canceled waiting for a page": func(ctx context.Context, a *fake.Agent) error {
			_, err := a.ListHistory(ctx, agent.HistoryQuery{Workspace: workspace})
			return err
		},
		"canceled waiting for a batch": func(ctx context.Context, a *fake.Agent) error {
			_, _, err := readAll(ctx, a)
			return err
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newAgent(t, script)
				release := a.HoldHistory()
				defer release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ended := make(chan error, 1)
				go func() { ended <- ask(ctx, a) }()
				synctest.Wait()
				if n := a.OpenHistories(); n != 1 {
					t.Errorf("%d open while held", n)
				}
				cancel()
				if err := <-ended; !errors.Is(err, context.Canceled) {
					t.Errorf("canceled: %v", err)
				}
				noTraces(t, a)
			})
		})
	}
}
