package codex

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

const elicitationParams = `{"threadId":"T","turnId":"turn-1","serverName":"mcp-test","mode":"form","message":"Set preferences","requestedSchema":{"type":"object","properties":{"name":{"type":"string","format":"email"},"enabled":{"type":"boolean"},"sizes":{"type":"array","items":{"type":"string","enum":["small","large"]}},"count":{"type":"integer"}},"required":["name"]}}`

func TestMCPFormElicitation(t *testing.T) {
	for _, action := range []string{"accept", "decline", "interrupt", "close", "unrenderable", "empty"} {
		t.Run(action, func(t *testing.T) {
			sc := newScripted(func(string, json.RawMessage) any { return struct{}{} })
			sc.srv.onIdle = func(s *server) { close(s.exited) }
			var output bytes.Buffer
			sc.srv.stdin = writer(func(b []byte) (int, error) {
				output.Write(b)
				return sc.write(b)
			})
			s := &session{srv: sc.srv, id: "T", parse: newThread(), events: make(chan agent.Event, 8), running: true, turn: "turn-1"}
			sc.srv.sessions[s.id] = s
			params := elicitationParams
			if action == "unrenderable" {
				params = strings.Replace(params, `"type":"boolean"`, `"type":"object"`, 1)
			}
			if action == "empty" {
				params = `{"threadId":"T","serverName":"mcp-test","mode":"form","requestedSchema":{"type":"object","properties":{}}}`
			}
			sc.srv.request(json.RawMessage("91"), askElicitation, json.RawMessage(params))
			want := `"action":"decline"`
			if action != "unrenderable" {
				if len(s.events) != 1 || output.Len() != 0 {
					t.Fatalf("expected a question card; wire = %s", &output)
				}
				a := (<-s.events).(agent.ApprovalRequested)
				if a.Tool != "mcp-test" || a.Action != agent.ActionQuestion || len(a.Input) != 0 ||
					len(a.Options) != 1 || a.Options[0].Kind != agent.Deny {
					t.Fatalf("approval = %+v", a)
				}
				var err error
				switch action {
				case "accept":
					if len(a.Questions) != 4 || a.Reason != "Set preferences" {
						t.Fatalf("form = %+v", a)
					}
					if err := s.RespondQuestion(t.Context(), a.ID, map[string][]string{"name": {"invalid"}}); err == nil {
						t.Fatal("accepted invalid email")
					}
					err = s.RespondQuestion(t.Context(), a.ID, map[string][]string{
						"name": {"user@example.com"}, "enabled": {"true"}, "sizes": {"small", "large"}, "count": {"4"},
					})
					want = `"action":"accept","content":{"count":4,"enabled":true,"name":"user@example.com","sizes":["small","large"]}`
				case "empty":
					err = s.RespondQuestion(t.Context(), a.ID, nil)
					want = `"action":"accept","content":{}`
				case "decline":
					err = s.RespondApproval(t.Context(), a.ID, "decline", "")
				case "interrupt":
					err = s.Interrupt(t.Context())
					want = `"action":"cancel"`
				case "close":
					err = s.Close()
					want = `"action":"cancel"`
				}
				if err != nil {
					t.Fatal(err)
				}
			} else if len(s.events) != 0 {
				t.Fatal("unrenderable schema produced an event")
			}
			if !strings.Contains(output.String(), `{"id":91,"result":{`+want+`}}`) {
				t.Fatalf("wire = %s", &output)
			}
		})
	}
}
