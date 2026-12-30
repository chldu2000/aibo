package model

import (
	"slices"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

func TestTurnGroups(t *testing.T) {
	user := func(turn string) Message { return Message{Kind: UserMessage, TurnID: turn} }
	reply := func(turn string) Message { return Message{Kind: AgentReply, TurnID: turn} }
	for name, tc := range map[string]struct {
		msgs []Message
		want []int
	}{
		"none":                       {nil, []int{}},
		"from before turns":          {[]Message{reply(""), user(""), reply(""), reply(""), user("")}, []int{0, 1, 1, 1, 2}},
		"two user messages in one":   {[]Message{user("a"), reply("a"), user("a"), reply("a"), user("b")}, []int{0, 0, 0, 0, 1}},
		"a turn with no user's":      {[]Message{user("a"), reply("b"), user("c")}, []int{0, 1, 2}},
		"old ones, then new":         {[]Message{user(""), reply(""), user("a"), reply("a")}, []int{0, 0, 1, 1}},
		"outside any turn":           {[]Message{user("a"), reply(""), user("b")}, []int{0, 0, 1}},
		"retried after another turn": {[]Message{user("a"), reply("b"), reply("a")}, []int{0, 1, 0}},
	} {
		if got := TurnGroups(tc.msgs); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// Only a turn that ended completed lets anything follow by itself.
func TestTurnSucceeded(t *testing.T) {
	now := time.Now()
	for _, r := range []agent.EndReason{agent.EndUnknown, agent.EndCanceled, agent.EndLimited, agent.EndRefused, agent.EndFailed, "brand_new"} {
		if (Turn{EndedAt: now, Reason: r}).Succeeded() {
			t.Errorf("%q succeeded", r)
		}
	}
	if (Turn{Reason: agent.EndCompleted}).Succeeded() || !(Turn{EndedAt: now, Reason: agent.EndCompleted}).Succeeded() {
		t.Error("a turn succeeds once it ended completed")
	}
}

func TestDeliveryFollows(t *testing.T) {
	all := []DeliveryState{Submitting, Submitted, Accepted, DeliveryFailed, DeliveryUnknown}
	want := map[DeliveryState][]DeliveryState{
		Submitting:      {Submitted, Accepted, DeliveryFailed, DeliveryUnknown},
		Submitted:       {Accepted, DeliveryFailed, DeliveryUnknown},
		Accepted:        nil,
		DeliveryFailed:  {Accepted},
		DeliveryUnknown: {Accepted, DeliveryFailed},
	}
	for from, tos := range want {
		for _, to := range all {
			if got := from.Follows(to); got != slices.Contains(tos, to) {
				t.Errorf("%s → %s: %v", from, to, got)
			}
		}
	}
}
