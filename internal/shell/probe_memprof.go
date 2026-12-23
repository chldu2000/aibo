//go:build memprof

package shell

import (
	"github.com/chldu2000/aibo/internal/model"
	"github.com/egoist/mygo/ui"
)

// ProbeReply exercises the completed reply renderer without session history.
func ProbeReply(text string) func(*ui.Context) {
	draw := ProbeMessage()
	return func(c *ui.Context) {
		draw(c, model.Message{Text: text, Kind: model.AgentReply, State: model.Done})
	}
}

func ProbeMessage() func(*ui.Context, model.Message) {
	var s Shell
	var v sessionView
	return func(c *ui.Context, m model.Message) {
		s.reply(c, &v, m)
	}
}
