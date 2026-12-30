package acp

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// Without promptCapabilities.image the session says it takes no images, and
// a turn with one is certainly not delivered.
func TestImagesUnsupported(t *testing.T) {
	if (&session{}).SupportsImages() || !(&session{image: true}).SupportsImages() {
		t.Error("SupportsImages does not follow the handshake")
	}
	err := (&session{}).Send(t.Context(), agent.Turn{Text: "x", Images: []agent.Image{{Path: "none.png", MIME: "image/png"}}})
	if !errors.Is(err, agent.ErrImagesUnsupported) || !agent.IsUndelivered(err) {
		t.Errorf("Send = %v", err)
	}
}

// Each stopReason of ACP v1, and what is none of them.
func TestEndReasons(t *testing.T) {
	for _, tc := range []struct {
		response string
		want     agent.TurnEnded
		fails    bool
	}{
		{`"result":{"stopReason":"end_turn"}`, agent.TurnEnded{Reason: agent.EndCompleted, Native: "end_turn"}, false},
		{`"result":{"stopReason":"cancelled"}`, agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: "cancelled"}, false},
		{`"result":{"stopReason":"max_tokens"}`, agent.TurnEnded{Reason: agent.EndLimited, Native: "max_tokens"}, false},
		{`"result":{"stopReason":"max_turn_requests"}`, agent.TurnEnded{Reason: agent.EndLimited, Native: "max_turn_requests"}, false},
		{`"result":{"stopReason":"refusal"}`, agent.TurnEnded{Reason: agent.EndRefused, Native: "refusal"}, false},
		{`"result":{"stopReason":"brand_new"}`, agent.TurnEnded{Native: "brand_new"}, false},
		{`"result":{}`, agent.TurnEnded{Interrupted: true}, true},
		{`"error":{"code":-32603,"message":"boom"}`, agent.TurnEnded{Interrupted: true, Reason: agent.EndFailed}, true},
	} {
		s := &session{active: 3, events: make(chan agent.Event, 8), log: agent.Discard}
		var m envelope
		if err := json.Unmarshal([]byte(`{"jsonrpc":"2.0","id":3,`+tc.response+`}`), &m); err != nil {
			t.Fatal(err)
		}
		s.response(m)
		close(s.events)
		var evs []agent.Event
		failed := false
		for e := range s.events {
			_, isFailed := e.(agent.Failed)
			failed = failed || isFailed
			evs = append(evs, e)
		}
		if len(evs) == 0 || evs[len(evs)-1] != tc.want || failed != tc.fails {
			t.Errorf("%s → %#v, want %#v", tc.response, evs, tc.want)
		}
	}
}
