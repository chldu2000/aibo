package codex

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

func probeLines(t *testing.T, name string) []json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + "-0.172.0.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var lines []json.RawMessage
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if !json.Valid(line) {
			t.Fatalf("invalid capture line: %s", line)
		}
		lines = append(lines, bytes.TrimSpace(line))
	}
	return lines
}

func probeMessage(t *testing.T, line json.RawMessage) message {
	t.Helper()
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func assertJSON(t *testing.T, got, want []byte) {
	t.Helper()
	var g, w any
	if json.Unmarshal(got, &g) != nil || json.Unmarshal(want, &w) != nil || !reflect.DeepEqual(g, w) {
		t.Fatalf("JSON = %s, want %s", got, want)
	}
}

func TestRequestUserInput(t *testing.T) {
	lines := probeLines(t, "user-input")
	for _, tc := range []struct {
		name string
		line int
	}{
		{"answer", 0}, {"other", 2}, {"decline", 4}, {"interrupt", 6}, {"turn end", 6}, {"resolved", 6}, {"secret free text", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newScripted(func(string, json.RawMessage) any { return struct{}{} })
			var wire, log bytes.Buffer
			sc.srv.log = slog.New(slog.NewTextHandler(&log, nil))
			sc.srv.stdin = writer(func(b []byte) (int, error) {
				wire.Write(b)
				return sc.write(b)
			})
			m := probeMessage(t, lines[tc.line])
			var ids struct{ ThreadID, TurnID string }
			if err := json.Unmarshal(m.Params, &ids); err != nil {
				t.Fatal(err)
			}
			s := newTestSession(sc)
			sc.srv.rekey(s, s.id, ids.ThreadID)
			s.id, s.turn, s.running = ids.ThreadID, ids.TurnID, true
			if tc.name == "secret free text" {
				var p struct {
					Questions []map[string]any `json:"questions"`
				}
				json.Unmarshal(m.Params, &p)
				p.Questions[0]["options"] = nil
				p.Questions[0]["isSecret"] = true
				p.Questions[0]["isOther"] = false
				m.Params, _ = json.Marshal(map[string]any{"threadId": ids.ThreadID, "turnId": ids.TurnID, "questions": p.Questions})
			}
			sc.srv.request(*m.ID, m.Method, m.Params)
			a := next(t, s).(agent.ApprovalRequested)
			if wire.Len() != 0 || a.Action != agent.ActionQuestion || a.ID == "" ||
				len(a.Options) != 1 || a.Options[0].Kind != agent.Deny || !a.Options[0].NoNote || len(a.Input) != 0 || len(a.Questions) != 2 {
				t.Fatalf("request = %+v, wire = %s", a, &wire)
			}
			q := a.Questions[0]
			if q.Key != "color" || q.Header != "Color" || q.Text == "" || q.Multi {
				t.Fatalf("question = %+v", q)
			}
			switch tc.name {
			case "answer", "other":
				if !q.Other || q.Secret || len(q.Options) != 2 || q.Options[0].Description == "" {
					t.Fatalf("question = %+v", q)
				}
				answers := map[string][]string{"color": {"Blue"}, "pets": {"Cat"}}
				if tc.name == "other" {
					if o := q.Options[0]; o.Value != "Red (Recommended)" || o.Label != o.Value {
						t.Fatalf("option = %+v", o)
					}
					if err := s.RespondQuestion(t.Context(), a.ID, map[string][]string{"color": {q.Options[0].Value}, "pets": {"Cat"}}); err != nil {
						t.Fatal(err)
					}
					assertJSON(t, wire.Bytes(), []byte(`{"id":0,"result":{"answers":{"color":{"answers":["Red (Recommended)"]},"pets":{"answers":["Cat"]}}}}`))
					wire.Reset()
					sc.srv.request(*m.ID, m.Method, m.Params)
					next(t, s)
					answers = map[string][]string{"color": {"Green, like moss"}, "pets": {"Green, like moss"}}
				}
				if err := s.RespondQuestion(t.Context(), a.ID, answers); err != nil {
					t.Fatal(err)
				}
				assertJSON(t, wire.Bytes(), lines[tc.line+1])
			case "secret free text":
				if !q.Secret || q.Other || len(q.Options) != 0 {
					t.Fatalf("question = %+v", q)
				}
				if err := s.RespondQuestion(t.Context(), a.ID, map[string][]string{"color": {"private-value"}, "pets": {"Cat"}}); err != nil {
					t.Fatal(err)
				}
				assertJSON(t, wire.Bytes(), []byte(`{"id":0,"result":{"answers":{"color":{"answers":["private-value"]},"pets":{"answers":["Cat"]}}}}`))
				if strings.Contains(log.String(), "private-value") {
					t.Fatal("secret answer was logged")
				}
			case "decline":
				if err := s.RespondApproval(t.Context(), a.ID, "decline", ""); err != nil {
					t.Fatal(err)
				}
				assertJSON(t, wire.Bytes(), lines[tc.line+1])
			default:
				replay := func(i int) {
					m := probeMessage(t, lines[i])
					sc.srv.notify(m.Method, m.Params)
				}
				if tc.name == "interrupt" {
					if err := s.Interrupt(t.Context()); err != nil {
						t.Fatal(err)
					}
					want := probeMessage(t, lines[7])
					got := sc.called(want.Method)
					if len(got) != 1 || bytes.Count(wire.Bytes(), []byte("\n")) != 1 {
						t.Fatalf("interrupt sent %s", &wire)
					}
					assertJSON(t, got[0], want.Params)
					replay(8)
				} else if tc.name == "resolved" {
					replay(8)
				}
				if tc.name != "turn end" && next(t, s) != (agent.ApprovalExpired{ID: a.ID}) {
					t.Fatal("the question did not expire")
				}
				replay(9)
				if e, ok := next(t, s).(agent.TurnEnded); !ok || !e.Interrupted {
					t.Fatalf("turn end = %+v", e)
				}
				wire.Reset()
				if err := s.RespondApproval(t.Context(), a.ID, "decline", ""); err == nil || wire.Len() != 0 {
					t.Fatalf("late decline = %v, wire = %s", err, &wire)
				}
			}
		})
	}
}
