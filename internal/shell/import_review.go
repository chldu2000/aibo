package shell

import (
	"errors"
	"slices"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// readNext previews the items one after another: a HistoryDiscovery looks at
// one session at a time. It is called each frame.
func (u *importer) readNext() {
	for {
		if u.reading == nil {
			i := slices.IndexFunc(u.items, func(it *importItem) bool { return !it.read })
			if i < 0 {
				return
			}
			u.reading = u.items[i]
			u.find.Preview(u.reading.id)
		}
		p := u.find.State().Preview
		if p.Loading {
			return
		}
		it := u.reading
		it.read, it.preview, it.err = true, p.Result, p.Err
		if p.Result != nil {
			it.title = nativeTitle(p.Result.Session)
		} else if p.Err == nil {
			it.err = agent.ErrHistoryInterrupted // the source was left
		}
		u.find.ClosePreview()
		u.reading = nil
	}
}

// reread has an item previewed, and confirmed, anew.
func (it *importItem) reread() {
	*it = importItem{id: it.id, title: it.title, ends: it.ends}
}

// pick is the item as confirmed, or why it cannot be imported.
func (it *importItem) pick() (workbench.HistoryPick, error) {
	if it.preview == nil {
		return workbench.HistoryPick{}, it.err
	}
	return it.preview.Confirm(it.distinct)
}

// ready tells whether the item can be imported now.
func (it *importItem) ready() bool {
	if !it.read || it.preview == nil {
		return false
	}
	_, err := it.pick()
	return err == nil
}

// settled tells whether nothing is left to do for the item: a session has it.
func (it *importItem) settled() bool {
	return it.sessionID() != ""
}

// sessionID is the session that has the item, "" for none known.
func (it *importItem) sessionID() string {
	var managed *workbench.HistoryManagedError
	if errors.As(it.err, &managed) {
		return managed.SessionID
	}
	if it.done && (it.result.Outcome == workbench.HistoryImported || it.result.Outcome == workbench.HistoryExisting) {
		return it.result.SessionID
	}
	return ""
}

func (s *Shell) importReviewPage(c *ui.Context, u *importer, open *bool) {
	t := c.Theme()
	u.readNext()
	ui.Text(c, locales.ImportReviewTitle()).Bold().TextColor(t.Text)
	ui.Scroll(c).Key("review").MaxHeight(400).MinWidth(0).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			for _, it := range u.items {
				if it.done && it.settled() {
					continue // imported before the others were previewed again
				}
				ui.Column(c).Key(it.id).Gap(6).Padding(10, 12).Radius(10).Background(t.Surface).MinWidth(0).Children(func() {
					ui.Text(c, it.title).Bold().TextColor(t.Text).MaxLines(1).Tooltip(it.id)
					s.importReviewItem(c, u, it)
				})
			}
		})
	})
	ui.Text(c, locales.ImportPrivacy()).FontSize(12).TextColor(t.TextMuted)
	ui.Text(c, locales.ImportNative()).FontSize(12).TextColor(t.TextMuted)
	var ready []*importItem
	unread := false
	for _, it := range u.items {
		unread = unread || !it.read
		if !it.settled() && it.ready() {
			ready = append(ready, it)
		}
	}
	n := len(ready)
	ui.Row(c).Gap(6).Children(func() {
		if ui.Button(c, locales.ImportBack()).Clicked() {
			u.find.ClosePreview()
			u.reading, u.page = nil, importChoosing
			if slices.ContainsFunc(u.items, func(it *importItem) bool { return it.done }) {
				u.look() // the list has what was imported since
			}
		}
		ui.Spacer(c)
		if ui.Button(c, locales.Cancel()).Clicked() {
			*open = false
		}
		// Until all are read, what is confirmed is not yet all on view.
		if ui.PrimaryButton(c, locales.ImportStart(n)).Disabled(n == 0 || unread).Clicked() && n > 0 && !unread {
			s.startImport(u, ready)
		}
	})
}

// importReviewItem says what an item holds, what it lacks, and what the user
// has to decide.
func (s *Shell) importReviewItem(c *ui.Context, u *importer, it *importItem) {
	t := c.Theme()
	small := func(text string, ink ui.Color) { ui.Text(c, text).FontSize(12).TextColor(ink).Selectable() }
	reread := func() {
		ui.Row(c).Children(func() {
			if ui.Button(c, locales.ImportReread()).Label(locales.ImportRereadLabel(it.title, it.id)).Clicked() {
				it.reread()
			}
		})
	}
	switch {
	case !it.read && it != u.reading:
		small(locales.ImportWaiting(), t.TextMuted)
		return
	case !it.read:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Label(locales.ImportReading())
			ui.Text(c, locales.ImportReading()).FontSize(12).TextColor(t.TextMuted)
		})
		return
	case it.sessionID() != "":
		small(locales.ImportExisting(), t.TextMuted)
		ui.Row(c).Children(func() { s.importOpenButton(c, it.sessionID(), it.title, it.id) })
		return
	case it.preview == nil:
		small(s.say(it.err), t.Warning)
		reread()
		return
	}
	p := it.preview
	line := locales.ImportMessages(p.Total)
	if at := p.Session.ActiveAt; !at.IsZero() {
		line += " · " + at.Local().Format("2006-01-02 15:04")
	}
	small(line, t.Text)
	if p.Support.Resume {
		small(locales.ImportResumable(), t.TextMuted)
	} else {
		small(locales.ImportViewOnly(), t.Warning)
	}
	gaps := make([]model.ImportGap, len(p.Gaps))
	for i, g := range p.Gaps {
		gaps[i] = model.ImportGap(g)
	}
	importGaps(c, gaps)
	if p.Session.Activity == agent.HistoryRunning {
		small(locales.ErrHistoryRunning(), t.Warning)
		reread()
	}
	if len(p.Suspected) > 0 {
		small(locales.ImportSuspected(), t.Warning)
		ui.Row(c).Gap(6).Wrap().Children(func() {
			for _, id := range p.Suspected {
				if x, ok := s.wb.Session(id); ok {
					s.importOpenButton(c, id, sessionTitle(x), s.agentName(x.Agent))
				}
			}
		})
		ui.Checkbox(c, &it.distinct, locales.ImportDistinct()).Label(locales.ImportDistinctLabel(it.title, it.id))
	}
	fold(c, locales.ImportEnds(), locales.ImportEndsLabel(it.title, it.id), &it.ends, func() {
		ui.Column(c).Gap(8).Padding(4, 0, 4, 12).Children(func() {
			for _, m := range p.Head {
				s.importMessage(c, p, m)
			}
			if between := p.Total - len(p.Head) - len(p.Tail); between > 0 {
				ui.Text(c, locales.ImportBetween(between)).FontSize(11).TextColor(t.TextMuted)
			}
			for _, m := range p.Tail {
				s.importMessage(c, p, m)
			}
		})
	})
}

// importOpenButton leaves the dialog for a session, if the workbench has it:
// another aibo may have imported it.
func (s *Shell) importOpenButton(c *ui.Context, sessionID, title, id string) {
	if _, ok := s.wb.Session(sessionID); !ok {
		return
	}
	if ui.Button(c, locales.ImportOpen()).Key(sessionID).Label(locales.ImportOpenLabel(title, id)).Clicked() {
		s.openImported(sessionID)
	}
}

// importMessage is a message of a preview, in short, as plain text.
func (s *Shell) importMessage(c *ui.Context, p *workbench.HistoryPreview, m model.Message) {
	t := c.Theme()
	ui.Column(c).Key(m.Seq).Gap(2).MinWidth(0).Children(func() {
		ui.Text(c, s.roleOf(model.Session{Agent: p.Session.Source.Agent}, m)).FontSize(11).TextColor(t.TextMuted)
		text := m.Text
		if m.Kind == model.ToolCall && m.Tool != nil {
			text = toolLabel(m)
		}
		if text != "" {
			ui.Text(c, oneLine(text, 400)).FontSize(12).TextColor(t.Text).Selectable()
		}
		for _, a := range m.Attachments {
			ui.Text(c, locales.AttachmentMissing(attachmentName(a))).FontSize(11).TextColor(t.TextMuted)
		}
	})
}
