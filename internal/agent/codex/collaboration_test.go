package codex

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func TestCollaborationModesFromCapture(t *testing.T) {
	lines := probeLines(t, "collaboration")
	sc := newScripted(func(method string, params json.RawMessage) any {
		switch method {
		case "collaborationMode/list":
			return probeMessage(t, lines[1]).Result
		case "thread/resume":
			return probeMessage(t, lines[4]).Result
		case "turn/start":
			return json.RawMessage(`{"turn":{"id":"T"}}`)
		case "thread/goal/get":
			return json.RawMessage(`{"goal":null}`)
		default:
			t.Errorf("unexpected method %s", method)
			return nil
		}
	})
	a := &Agent{srv: sc.srv}
	list, err := a.CollaborationModes(t.Context())
	want := []agent.CollaborationMode{{ID: "plan", Name: "Plan"}, {ID: "default", Name: "Default", Default: true}}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("presets = %+v, %v", list, err)
	}
	assertJSON(t, sc.called("collaborationMode/list")[0], probeMessage(t, lines[0]).Params)

	native, err := a.Start(t.Context(), agent.StartOptions{ResumeID: "previous"})
	if err != nil {
		t.Fatal(err)
	}
	s := native.(*session)
	checkReported := func(mode string, resumed bool) {
		t.Helper()
		for range 4 {
			if e, ok := next(t, s).(agent.CollaborationModeReported); ok {
				if e.ID != mode || e.Resumed != resumed {
					t.Fatalf("reported = %+v, want %s (resumed %t)", e, mode, resumed)
				}
				return
			}
		}
		t.Fatal("missing collaboration mode report")
	}
	checkReported("plan", true)
	if got := resumedCollaborationMode(probeMessage(t, lines[7]).Result); got != "default" {
		t.Fatalf("resumed in %q", got)
	}
	nested := func(params json.RawMessage) json.RawMessage {
		t.Helper()
		var p map[string]json.RawMessage
		if err := json.Unmarshal(params, &p); err != nil {
			t.Fatal(err)
		}
		return p["collaborationMode"]
	}
	for i, tc := range []struct {
		mode string
		line int
	}{{"plan", 2}, {"default", 5}} {
		if err := s.Send(t.Context(), agent.Turn{Text: "hello", CollaborationMode: tc.mode}); err != nil {
			t.Fatal(err)
		}
		assertJSON(t, nested(sc.called("turn/start")[i]), nested(probeMessage(t, lines[tc.line]).Params))
		notice := probeMessage(t, lines[tc.line+1])
		sc.srv.notify(notice.Method, notice.Params)
		checkReported(tc.mode, false)
		s.notify(s.id, "turn/completed", json.RawMessage(`{"turn":{"id":"T","status":"completed"}}`))
		next(t, s)
	}
	if err := s.SetModel(t.Context(), "other-model", "high"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), agent.Turn{Text: "again", CollaborationMode: "plan"}); err != nil {
		t.Fatal(err)
	}
	assertJSON(t, nested(sc.called("turn/start")[2]), []byte(`{"mode":"plan","settings":{"model":"other-model","reasoning_effort":"high","developer_instructions":null}}`))
}

func TestProposedPlanIsAReply(t *testing.T) {
	m := probeMessage(t, probeLines(t, "collaboration")[8])
	events := newThread().handle(m.Method, m.Params)
	if len(events) != 1 {
		t.Fatalf("plan events = %+v", events)
	}
	if e, ok := events[0].(agent.ReplyDone); !ok || e.Text == "" {
		t.Fatalf("plan event = %+v", events[0])
	}
}
