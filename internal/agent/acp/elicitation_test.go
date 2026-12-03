package acp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

type elicitationWire struct {
	bytes.Buffer
	onClose func()
}

func (w *elicitationWire) Close() error {
	w.onClose()
	return nil
}

func formSession() (*session, *elicitationWire) {
	s := &session{id: "test-session", active: 1, log: agent.Discard,
		events: make(chan agent.Event, 4), writeLock: make(chan struct{}, 1),
		done: make(chan struct{}), stopping: make(chan struct{})}
	wire := &elicitationWire{onClose: func() { close(s.done) }}
	s.stdin = wire
	return s, wire
}

func openCodeForm(t *testing.T) envelope {
	t.Helper()
	// This request mirrors OpenCode's schema builder from probe 35. The real
	// run reached initialize, then hit the provider's free usage limit.
	raw, err := os.ReadFile("testdata/opencode-form-shaped.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var m envelope
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOpenCodeFormAnswer(t *testing.T) {
	s, wire := formSession()
	s.incoming(openCodeForm(t))
	if len(s.events) != 1 || wire.Len() != 0 {
		t.Fatalf("expected one question request; wire = %s", wire)
	}
	a := (<-s.events).(agent.ApprovalRequested)
	qs := a.Questions
	if a.ToolID != "question-tool" || a.Reason != "Your preferences" || a.Action != agent.ActionQuestion ||
		len(qs) != 8 || qs[0].Key != "z_color" || qs[0].Header != "A color" || qs[0].Text != "Pick a color" ||
		qs[0].Custom == nil || qs[0].Custom.Key != "z_color_custom" || !qs[1].Multi || qs[1].Custom == nil ||
		qs[6].Key != "not_adjacent_custom" || qs[6].Custom != nil || qs[7].Other {
		t.Fatalf("questions = %+v", a)
	}
	if err := s.RespondQuestion(t.Context(), a.ID, map[string][]string{"enabled": {"false"}}); err == nil {
		t.Fatal("accepted incomplete form")
	}
	if err := s.RespondQuestion(t.Context(), a.ID, map[string][]string{
		"z_color_custom": {"Moss green"}, "pets": {"cat"}, "pets_custom": {"Kiwi"}, "name": {"Alex"},
		"seats": {"2.0"}, "weight": {"1.25"}, "enabled": {"false"}, "extra": {"ignored"},
	}); err != nil {
		t.Fatal(err)
	}
	want := `{"id":"ask","jsonrpc":"2.0","result":{"action":"accept","content":{"enabled":false,"name":"Alex","pets":["cat"],"pets_custom":"Kiwi","seats":2,"weight":1.25,"z_color_custom":"Moss green"}}}`
	if got := strings.TrimSpace(wire.String()); got != want {
		t.Fatalf("reply = %s", got)
	}
}

func TestACPFormDeclineAndCancel(t *testing.T) {
	for _, action := range []string{"decline", "interrupt", "close"} {
		t.Run(action, func(t *testing.T) {
			s, wire := formSession()
			s.incoming(openCodeForm(t))
			a := (<-s.events).(agent.ApprovalRequested)
			var err error
			want := "cancel"
			switch action {
			case "decline":
				want = "decline"
				err = s.RespondApproval(t.Context(), a.ID, a.Options[0].ID, "")
			case "interrupt":
				err = s.Interrupt(t.Context())
			case "close":
				err = s.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(wire.String(), `"id":"ask"`) != 1 ||
				!strings.Contains(wire.String(), `"result":{"action":"`+want+`"}`) {
				t.Fatalf("wire = %s", wire)
			}
			if err := s.RespondApproval(t.Context(), a.ID, "decline", ""); err == nil {
				t.Fatal("form is still pending")
			}
		})
	}
}

func TestACPFormUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name, params, reply, warning string
	}{
		{"missing mode", `{"sessionId":"test-session"}`, `"code":-32602`, ""},
		{"url", `{"mode":"url","requestId":5}`, `"code":-32602`, ""},
		{"request scope", `{"mode":"form","requestId":5}`, `"action":"decline"`, ""},
		{"bad schema", `{"mode":"form","sessionId":"test-session","requestedSchema":{"type":"object","properties":{"bad":{"type":"object","description":"private value"}}}}`, `"action":"decline"`, "description,type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, wire := formSession()
			var logs bytes.Buffer
			s.log = slog.New(slog.NewJSONHandler(&logs, nil))
			s.incoming(envelope{ID: json.RawMessage("0"), Method: "elicitation/create", Params: json.RawMessage(tc.params)})
			if !strings.Contains(wire.String(), tc.reply) || len(s.events) != 0 {
				t.Fatalf("wire = %s, events = %d", wire, len(s.events))
			}
			if tc.warning != "" && (!strings.Contains(logs.String(), tc.warning) ||
				!strings.Contains(logs.String(), `"level":"WARN"`) || strings.Contains(logs.String(), "private value")) {
				t.Fatalf("warning = %s", &logs)
			}
		})
	}
}
