package shell

import (
	"math"
	"strings"

	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

func detailContext(c *ui.Context, used, size int) {
	t := c.Theme()
	window := contextTokens(size)
	if used == 0 {
		label := locales.ContextUnknown()
		if size > 0 {
			label = locales.ContextWindowOnly(window)
		}
		ui.Text(c, label).FontSize(11).TextColor(t.TextMuted)
		return
	}
	count := contextTokens(used)
	if size == 0 {
		ui.Text(c, count).FontSize(12).TextColor(t.Text)
		return
	}
	ratio := float64(used) / float64(size)
	ui.Text(c, locales.ContextUsage(count, window, int(math.Round(100*ratio)))).FontSize(12).TextColor(t.Text)
	ui.Progress(c, min(ratio, 1)).Height(3).Radius(1.5).Label(locales.ContextUsageProgress())
}

func contextTokens(n int) string {
	return strings.Replace(kTokens(n), ".0k", "k", 1)
}
