package shell

import (
	"context"

	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// startImport imports items, all ready, and shows how it goes. A lone one
// opens once it is in.
func (s *Shell) startImport(u *importer, items []*importItem) {
	var batch []*importItem
	var picks []workbench.HistoryPick
	for _, it := range items {
		p, err := it.pick()
		if err != nil {
			continue
		}
		it.importing, it.done, it.result = true, false, workbench.HistoryImportResult{}
		batch, picks = append(batch, it), append(picks, p)
	}
	if len(batch) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.batch, u.cancel, u.stopping, u.page = batch, cancel, false, importEnding
	ended := func(i int, r workbench.HistoryImportResult) {
		batch[i].importing, batch[i].done, batch[i].result = false, true, r
	}
	go func() {
		defer cancel()
		all := s.wb.ImportHistory(ctx, picks, func(i int, r workbench.HistoryImportResult) {
			s.later(func() { ended(i, r) })
		})
		s.later(func() {
			// Those canceled were not told one by one.
			for i, r := range all {
				ended(i, r)
			}
			u.cancel = nil
			if s.importer != u {
				return // closed meanwhile
			}
			if len(u.items) == 1 && !u.stopping && all[0].Outcome == workbench.HistoryImported {
				s.openImported(all[0].SessionID)
			}
		})
	}()
}

func (s *Shell) importResultsPage(c *ui.Context, u *importer, open *bool) {
	t := c.Theme()
	running := u.cancel != nil
	ui.Text(c, locales.ImportResults()).Bold().TextColor(t.Text)
	done := 0
	for _, it := range u.batch {
		if it.done {
			done++
		}
	}
	if running {
		ui.Text(c, locales.ImportProgress(done, len(u.batch))).FontSize(12).TextColor(t.TextMuted)
		ui.Progress(c, float64(done)/float64(len(u.batch))).Height(4).Radius(2).Label(locales.ImportProgressLabel())
	}
	var failed, rest []*importItem
	ui.Scroll(c).Key("results").MaxHeight(400).MinWidth(0).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			working := false
			for _, it := range u.items {
				first := it.importing && !working
				working = working || it.importing
				s.importResult(c, it, first, running)
				switch {
				case it.importing || it.settled():
				case it.done && it.result.Outcome != workbench.HistoryOutdated:
					failed = append(failed, it)
				default:
					rest = append(rest, it)
				}
			}
		})
	})
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Spacer(c)
		if running {
			if u.stopping {
				ui.Text(c, locales.ImportStopping()).FontSize(12).TextColor(t.TextMuted)
			}
			if ui.Button(c, locales.ImportStop()).Disabled(u.stopping).Clicked() && !u.stopping {
				u.stopping = true
				u.cancel()
			}
			return
		}
		if len(rest) > 0 && ui.Button(c, locales.ImportRecheck()).Clicked() {
			for _, it := range rest {
				it.reread()
			}
			u.page = importReviewing
		}
		if len(failed) > 0 && ui.Button(c, locales.ImportRetry()).Clicked() {
			s.startImport(u, failed)
		}
		if ui.PrimaryButton(c, locales.ImportClose()).Clicked() {
			*open = false
		}
	})
}

// importResult is what became of an item. working is set for the one being
// imported, running while the batch is: opening a session closes the dialog,
// which would cancel the rest, so it has to wait.
func (s *Shell) importResult(c *ui.Context, it *importItem, working, running bool) {
	t := c.Theme()
	symbol, ink, text := "exclamationmark.circle", t.Warning, ""
	switch {
	case working:
		text, ink = locales.ImportWorking(), t.TextMuted
	case it.importing:
		symbol, text, ink = "circle.dotted", locales.ImportWaiting(), t.TextMuted
	case it.done && it.result.Outcome == workbench.HistoryImported:
		symbol, text, ink = "checkmark.circle", locales.ImportDone(), t.Text
	case it.settled():
		symbol, text, ink = "info.circle", locales.ImportExisting(), t.Text
	case it.done && it.result.Outcome == workbench.HistoryNotTried:
		text = locales.ImportCanceled()
	case it.done:
		text = withDetail(locales.ImportFailed(), s.say(it.result.Err))
	default:
		_, err := it.pick()
		text = withDetail(locales.ImportFailed(), s.say(err))
	}
	ui.Row(c).Key(it.id).Gap(8).AlignItems(ui.Center).Children(func() {
		if working {
			ui.Spinner(c).FontSize(12).Label(text)
		} else {
			icon(c, symbol).Size(13).Color(ink)
		}
		ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, it.title).TextColor(t.Text).MaxLines(1).Tooltip(it.id)
			ui.Text(c, text).FontSize(12).TextColor(ink).Selectable()
		})
		switch id := it.sessionID(); {
		case id == "":
		case running:
			ui.Button(c, locales.ImportOpen()).Key(id).Label(locales.ImportOpenLabel(it.title, it.id)).Disabled(true)
		default:
			s.importOpenButton(c, id, it.title, it.id)
		}
	})
}
