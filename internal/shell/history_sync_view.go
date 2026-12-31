package shell

import (
	"fmt"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// What the dialog of history_sync.go shows, and the banner that leads to it.

// heldBanner says why the native session was not resumed, and leads to what can
// be done.
func (s *Shell) heldBanner(c *ui.Context, id string, check *workbench.HistoryCheck) {
	ui.Row(c).Gap(8).Padding(8, 12).Radius(14).AlignItems(ui.Center).Material(glass.Glass{Tint: tinted(c, ui.RGBA(255, 150, 0, 0.25))}).Children(func() {
		ui.Text(c, s.sayHeld(check)).TextColor(c.Theme().Text).Grow(1).Shrink(1).MinWidth(0)
		if ui.Button(c, locales.SyncReview()).Clicked() {
			s.openSync(id, check)
		}
	})
}

func (s *Shell) syncDialog(c *ui.Context) {
	u := s.syncing
	if u == nil {
		return
	}
	x, ok := s.wb.Session(u.session)
	if !ok {
		s.closeSync()
		return
	}
	t := c.Theme()
	open := true
	waiting := s.heldBack(x.ID)
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(560).Gap(10).Children(func() {
			ui.Text(c, locales.SyncTitle(sessionTitle(x))).Bold().TextColor(t.Text).MaxLines(2)
			ui.Scroll(c).Key("sync").MaxHeight(420).MinWidth(0).Children(func() {
				ui.Column(c).Gap(8).MinWidth(0).Children(func() { s.syncFound(c, x, u) })
			})
			if waiting.any() {
				text := oneLine(waiting.text, 200)
				if text == "" {
					text = locales.QueueNoText()
				}
				ui.Text(c, locales.SyncWaiting(text)).FontSize(12).TextColor(t.Text).MaxLines(2)
			}
			s.syncActions(c, x, u, waiting, &open)
		})
	})
	if !open && s.syncing == u {
		s.closeSync()
	}
}

// syncFound says what the check found.
func (s *Shell) syncFound(c *ui.Context, x model.Session, u *historySync) {
	t := c.Theme()
	small := func(text string, ink ui.Color) { ui.Text(c, text).FontSize(12).TextColor(ink).Selectable() }
	if u.changed {
		small(locales.SyncChanged(), t.Warning)
	}
	if u.step != syncIdle {
		what := locales.SyncChecking()
		switch u.step {
		case syncAppending:
			what = locales.SyncAppending()
		case syncSaving:
			what = locales.SyncSaving()
		}
		ui.Row(c).Key("step").Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Label(what)
			ui.Text(c, what).FontSize(12).TextColor(t.TextMuted)
		})
	}
	if u.err != nil {
		small(s.say(u.err), t.Warning)
	}
	if u.done != nil {
		if u.done.To > 0 {
			small(locales.SyncDone(u.done.To-u.done.From+1), t.Text)
		} else {
			small(locales.SyncDoneUpdated(), t.Text)
		}
		if n := len(u.done.Kept); n > 0 {
			small(locales.SyncKept(n), t.TextMuted)
		}
		return
	}
	check := u.check
	if check == nil {
		return
	}
	switch check.Outcome {
	case workbench.HistoryCurrent:
		small(locales.SyncCurrent(), t.Text)
	case workbench.HistoryAdded:
		s.syncAdded(c, x, check)
	case workbench.HistoryConflict:
		small(withDetail(locales.SyncConflict(), s.say(check.Err)), t.Warning)
		small(locales.SyncConflictKept(), t.Text)
		small(locales.SyncNativeNow(check.Total), t.TextMuted)
		s.syncMessages(c, check)
		if s.snapshotOf(check) != "" {
			small(locales.SyncSnapshotDone(), t.Text)
		}
	default:
		small(withDetail(locales.SyncUnreadable(), s.say(check.Err)), t.Warning)
		small(locales.SyncUnreadableKept(), t.Text)
	}
	if !mayDiffer(x, check) {
		return
	}
	small(locales.SyncDiffer(), t.Warning)
	if check.Outcome == workbench.HistoryConflict && !check.Support.Resume {
		small(locales.SyncCannotResume(), t.Warning)
	}
	ui.Checkbox(c, &u.sure, locales.SyncSure()).Disabled(u.step != syncIdle)
}

// mayDiffer reports whether the user can go on in the native session in spite
// of what a check found. One the Agent cannot resume then fails as any does,
// and offers to begin anew.
func mayDiffer(x model.Session, check *workbench.HistoryCheck) bool {
	return !readOnlyImport(x) && (check.Outcome == workbench.HistoryConflict || check.Outcome == workbench.HistoryUnreadable)
}

// syncAdded shows what would be added, and where.
func (s *Shell) syncAdded(c *ui.Context, x model.Session, check *workbench.HistoryCheck) {
	t := c.Theme()
	small := func(text string, ink ui.Color) { ui.Text(c, text).FontSize(12).TextColor(ink).Selectable() }
	if check.Total > 0 {
		line := locales.SyncAdded(check.Total)
		if at := check.Session.ActiveAt; !at.IsZero() {
			line += " · " + importTime(at)
		}
		small(line, t.Text)
		if msgs := s.view(x.ID).msgs; len(msgs) > 0 {
			last := msgs[len(msgs)-1].Seq
			small(locales.SyncRange(fmt.Sprint(last+1), fmt.Sprint(last+check.Total)), t.TextMuted)
		}
	}
	if check.Updated > 0 {
		small(locales.SyncUpdated(check.Updated), t.Text)
	}
	if check.Total == 0 && check.Updated == 0 {
		small(locales.SyncAddedNotes(), t.Text)
	}
	if n := len(check.Gaps); n > 0 {
		small(locales.SyncGaps(n), t.Warning)
	}
	s.syncMessages(c, check)
	small(locales.ImportPrivacy(), t.TextMuted)
}

// syncMessages are the first and last messages of a check.
func (s *Shell) syncMessages(c *ui.Context, check *workbench.HistoryCheck) {
	if check.Total == 0 {
		return
	}
	t := c.Theme()
	p := &workbench.HistoryPreview{Session: check.Session}
	ui.Column(c).Key("messages").Gap(8).Padding(10, 12).Radius(10).Background(t.Surface).MinWidth(0).Children(func() {
		for _, m := range check.Head {
			s.importMessage(c, p, m)
		}
		if between := check.Total - len(check.Head) - len(check.Tail); between > 0 {
			ui.Text(c, locales.ImportBetween(between)).FontSize(11).TextColor(t.TextMuted)
		}
		for _, m := range check.Tail {
			s.importMessage(c, p, m)
		}
	})
}

// syncActions are the dialog's buttons. The one that closes it is always there,
// and changes nothing.
func (s *Shell) syncActions(c *ui.Context, x model.Session, u *historySync, waiting heldMessage, open *bool) {
	busy, check := u.step != syncIdle, u.check
	ui.Row(c).Gap(6).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		leave := locales.ImportClose()
		switch {
		case waiting.any():
			leave = locales.SyncHold()
		case busy:
			leave = locales.Cancel()
		case u.done == nil && check != nil && check.Outcome == workbench.HistoryAdded:
			leave = locales.Cancel()
		case check != nil && check.Outcome == workbench.HistoryConflict:
			leave = locales.SyncKeep()
		}
		if ui.Button(c, leave).Key("leave").Clicked() {
			*open = false
			return
		}
		if u.done != nil {
			return
		}
		if (check != nil || u.err != nil) && ui.Button(c, locales.SyncRecheck()).Key("recheck").Disabled(busy).Clicked() && !busy {
			s.recheck(u, false)
			return
		}
		if check == nil {
			return
		}
		switch check.Outcome {
		case workbench.HistoryCurrent:
			if waiting.any() && ui.PrimaryButton(c, locales.SyncSend()).Key("send").Disabled(busy).Clicked() && !busy {
				s.sendHeld(u, waiting)
			}
		case workbench.HistoryAdded:
			label := locales.SyncAppend()
			if waiting.any() {
				label = locales.SyncAppendSend()
			}
			if ui.PrimaryButton(c, label).Key("append").Disabled(busy).Clicked() && !busy {
				s.appendNative(u, waiting)
			}
		case workbench.HistoryConflict:
			if id := s.snapshotOf(check); id != "" {
				if ui.Button(c, locales.SyncSnapshotOpen()).Key("snapshot").Clicked() {
					s.closeSync()
					s.openImported(id)
					return
				}
			} else if ui.Button(c, locales.SyncSnapshot()).Key("snapshot").Disabled(busy).Clicked() && !busy {
				s.saveSnapshot(u)
			}
		}
		if !mayDiffer(x, check) {
			return
		}
		label := locales.SyncContinue()
		if waiting.any() {
			label = locales.SyncContinueSend()
		}
		off := busy || !u.sure || u.step != syncIdle
		if ui.Button(c, label).Key("continue").Disabled(off).Clicked() && !off {
			s.continueNative(u, waiting)
		}
	})
}
