package shell

import (
	"errors"
	"fmt"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Going back to before a turn (workbench.PreviewRollback, RollBack): a
// dialog that shows what it would do, offers a fork first, and does only what
// was chosen on it.

// goingBack is the dialog. The main thread owns it.
type goingBack struct {
	session string
	message model.Message
	// preview is nil while it is looked up, or when err says why it is not.
	preview *workbench.RollbackPreview
	err     error
	// stale is set when the preview confirmed no longer held: this is a new
	// one.
	stale  bool
	choice workbench.RollbackChoice
	doing  bool
	result *workbench.RollbackResult
}

// openRollback opens the dialog for the turn m began.
func (s *Shell) openRollback(x model.Session, m model.Message, stale bool) {
	b := &goingBack{session: x.ID, message: m, stale: stale}
	s.back = b
	go func() {
		p, err := s.wb.PreviewRollback(x.ID, m.Seq)
		s.later(func() {
			if b.err = err; err == nil {
				// The files only when asked for.
				b.preview, b.choice.Context = &p, p.Context == nil
			}
		})
	}()
}

func (s *Shell) rollBack(x model.Session, b *goingBack) {
	b.doing = true
	p, choice := *b.preview, b.choice
	go func() {
		r, err := s.wb.RollBack(b.session, p, choice)
		s.later(func() {
			b.doing = false
			switch {
			case errors.Is(err, workbench.ErrPreviewStale) && s.back == b:
				s.openRollback(x, b.message, true)
			case err != nil:
				b.err = err
			case r.Whole() && r.Skipped == 0 && s.back == b:
				s.back = nil // the marker says so
			default:
				b.result = &r
			}
		})
	}()
}

func (s *Shell) rollbackDialog(c *ui.Context) {
	b := s.back
	if b == nil {
		return
	}
	x, ok := s.wb.Session(b.session)
	if !ok {
		s.back = nil
		return
	}
	t := c.Theme()
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(520).Gap(10).Children(func() {
			ui.Text(c, locales.RollbackTitle(fmt.Sprint(b.message.Seq))).Bold().TextColor(t.Text)
			switch {
			case b.result != nil:
				s.rollbackResult(c, b.result)
			case b.err != nil:
				ui.Text(c, s.failed(locales.RollbackFailed, b.err)).FontSize(12).TextColor(t.Danger).Selectable()
			case b.preview == nil:
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Label(locales.RollbackLooking())
					ui.Text(c, locales.RollbackLooking()).FontSize(12).TextColor(t.TextMuted)
				})
			default:
				s.rollbackPreview(c, x, b, &open)
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				if b.result != nil || b.err != nil {
					if ui.PrimaryButton(c, locales.Ok()).Clicked() {
						open = false
					}
					return
				}
				if b.doing {
					ui.Text(c, locales.RollingBack()).FontSize(12).TextColor(t.TextMuted)
				}
				if ui.Button(c, locales.Cancel()).Disabled(b.doing).Clicked() {
					open = false
				}
				none := b.preview == nil || b.preview.Blocked != nil || b.choice == workbench.RollbackChoice{}
				if ui.Button(c, locales.RollbackConfirm()).TextColor(t.Danger).Disabled(none || b.doing).Clicked() {
					s.rollBack(x, b)
				}
			})
		})
	})
	// What is under way is waited for: its result shows here.
	if !open && !b.doing && s.back == b {
		s.back = nil
	}
}

// rollbackPreview shows what would leave the context and be written over. A
// fork, which keeps both, comes first.
func (s *Shell) rollbackPreview(c *ui.Context, x model.Session, b *goingBack, open *bool) {
	t, p := c.Theme(), b.preview
	small := func(text string, col ui.Color) { ui.Text(c, text).FontSize(12).TextColor(col) }
	if b.stale {
		small(locales.ErrPreviewStale(), t.Warning)
	}
	// The composer of the fork is the main window's: a session's own window
	// forks without the message.
	if p.Context == nil && (s.opts.Only == "" || p.After != 0) {
		small(locales.RollbackForkFirst(), t.Text)
		ui.Row(c).Children(func() {
			if ui.PrimaryButton(c, locales.RollbackFork()).Disabled(b.doing).Clicked() {
				*open = false
				if s.opts.Only == "" {
					s.editResend(x, b.message)
				} else {
					s.forkFrom(x, p.After)
				}
			}
		})
	}
	if p.Blocked != nil {
		small(withDetail(locales.RollbackBlocked(), s.say(p.Blocked)), t.Warning)
	}

	small(locales.RollbackTurns(len(p.Turns)), t.TextMuted)
	ui.Scroll(c).Key("turns").MaxHeight(140).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			for _, turn := range p.Turns {
				ui.Text(c, locales.RollbackTurn(turn.Messages, fmt.Sprint(turn.Seq), turn.Text)).FontSize(12).TextColor(t.Text).MaxLines(1)
			}
		})
	})
	if p.Context != nil {
		small(withDetail(locales.RollbackNoContext(), s.say(p.Context)), t.Warning)
	} else {
		ui.Checkbox(c, &b.choice.Context, locales.RollbackContext()).Disabled(b.doing)
	}

	f := p.Files
	switch {
	case p.FilesErr != nil:
		small(s.failed(locales.RollbackFilesUnknown, p.FilesErr), t.Warning)
		return
	case f == nil:
		// The Agent has no checkpoint: there is nothing to offer.
		small(locales.RollbackFilesStay(), t.TextMuted)
		return
	case len(f.Files) == 0:
		small(locales.RollbackFilesSame(), t.TextMuted)
	default:
		ui.Checkbox(c, &b.choice.Files, locales.RollbackFiles(len(f.Files), f.Insertions, f.Deletions)).Disabled(b.doing)
		later := false
		ui.Scroll(c).Key("files").MaxHeight(140).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				for _, file := range f.Files {
					text, col := file.Path, t.Text
					if file.Later {
						text, col, later = locales.RollbackFileLater(file.Path), t.Warning, true
					}
					ui.Text(c, text).FontSize(12).TextColor(col).MaxLines(1).TruncateMiddle()
				}
			})
		})
		if later {
			small(locales.RollbackLaterNote(), t.Warning)
		}
		small(locales.RollbackCoverage(), t.TextMuted)
	}
	if f.Skipped > 0 {
		small(locales.RollbackSkippedFiles(f.Skipped), t.Warning)
	}
}

// rollbackResult says what became of the context and of the files, each by
// itself.
func (s *Shell) rollbackResult(c *ui.Context, r *workbench.RollbackResult) {
	t := c.Theme()
	line := func(text string, ok bool, err error) {
		symbol, col := "checkmark.circle", t.Text
		if !ok {
			symbol, col = "exclamationmark.circle", t.Warning
		}
		ui.Row(c).Gap(6).AlignItems(ui.Start).Children(func() {
			icon(c, symbol).Size(13).Color(col)
			ui.Text(c, withDetail(text, s.say(err))).FontSize(12).TextColor(col).Selectable().Grow(1).Shrink(1).MinWidth(0)
		})
	}
	switch r.Files {
	case workbench.RollbackDone:
		line(locales.RolledFiles(r.Restored), true, nil)
	case workbench.RollbackPartial:
		line(locales.RolledFilesPartly(r.Restored, len(r.Left)), false, nil)
		for _, path := range r.Left {
			ui.Text(c, path).FontSize(12).TextColor(t.Text).MaxLines(1).TruncateMiddle().Padding(0, 0, 0, 19)
		}
	case workbench.RollbackFailed:
		line(locales.RolledFilesNot(), false, r.FilesErr)
	case workbench.RollbackUnknown:
		line(locales.RolledFilesUnknown(), false, r.FilesErr)
	}
	if r.Skipped > 0 {
		line(locales.RollbackSkippedFiles(r.Skipped), false, nil)
	}
	switch r.Context {
	case workbench.RollbackDone:
		line(locales.RolledContext(), true, nil)
	case workbench.RollbackSkipped:
		line(locales.RolledContextSkipped(), false, nil)
	case workbench.RollbackFailed:
		line(locales.RolledContextNot(), false, r.ContextErr)
	case workbench.RollbackUnknown:
		line(locales.RolledContextUnknown(), false, r.ContextErr)
	}
	if !r.Whole() {
		ui.Text(c, locales.RollbackPaused()).FontSize(12).TextColor(t.TextMuted)
	}
}

// rollbackWords is what the markers of going back say.
func rollbackWords(mk model.Marker) string {
	from := fmt.Sprint(mk.From)
	switch {
	case mk.Kind == model.RolledBack:
		return locales.MarkerRolledBack(from, fmt.Sprint(mk.AfterSeq))
	case mk.Stopped:
		return locales.MarkerFilesUnknown(from)
	case mk.Skipped > 0:
		return locales.MarkerFilesPartly(mk.Files, mk.Skipped, from)
	}
	return locales.MarkerFiles(mk.Files, from)
}
