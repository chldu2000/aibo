package shell

import (
	"testing"

	"github.com/chldu2000/aibo/internal/model"
)

// Choosing goes by the turns the messages name: a message the user added
// to a turn begins none.
func TestSelectionKeepsTurnsWhole(t *testing.T) {
	v := &sessionView{}
	for i, m := range []model.Message{
		{Kind: model.UserMessage}, {Kind: model.AgentReply}, // from before turns
		{Kind: model.UserMessage, TurnID: "a"}, {Kind: model.AgentReply, TurnID: "a"},
		{Kind: model.UserMessage, TurnID: "a"}, {Kind: model.AgentReply, TurnID: "a"},
		{Kind: model.UserMessage, TurnID: "b"}, {Kind: model.AgentReply, TurnID: "b"},
	} {
		m.Seq, m.State = i+1, model.Done
		v.msgs = append(v.msgs, m)
	}
	for n, want := range map[int]int{1: 7, 2: 3, 3: 1, 9: 1} {
		if from, to, ok := v.recent(n); !ok || from != want || to != 8 {
			t.Errorf("the last %d turns are %d–%d, want %d–8", n, from, to, want)
		}
	}
	for _, tc := range [][4]int{{6, 6, 3, 6}, {4, 7, 3, 8}, {2, 2, 1, 2}} {
		v.choose(tc[0], tc[1])
		v.wholeTurns()
		if v.sel.from != tc[2] || v.sel.to != tc[3] {
			t.Errorf("%d–%d widens to %d–%d, want %d–%d", tc[0], tc[1], v.sel.from, v.sel.to, tc[2], tc[3])
		}
	}
}
