package shell

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Importing an Agent's past sessions into a workspace: a dialog that lists
// them, previews those chosen (import_review.go), and imports what the user
// confirmed (import_results.go). Closing it cancels what it reads or imports.

// importPage is a page of the dialog.
type importPage int

const (
	importChoosing importPage = iota
	importReviewing
	importEnding // importing, and the results
)

// importer is the dialog. The main thread owns it.
type importer struct {
	ws   model.Workspace
	find *workbench.HistoryDiscovery
	page importPage

	// agents are the sources offered, as when it opened; names tells those
	// called the same apart.
	agents []workbench.AgentInfo
	names  []string
	// source is the Agent chosen, from 1, and archived whether to list the
	// archived sessions; asked and askedArchived are what was last looked up.
	source, asked           int
	archived, askedArchived bool
	// canArchive stays while the source is asked again.
	canArchive bool
	chosen     map[string]*bool // by native ID
	nativeID   string

	items []*importItem
	// reading is the item being previewed.
	reading *importItem
	// batch is what is or was last imported, cancel stops it, nil when it
	// ended; stopping is set once the user did.
	batch    []*importItem
	cancel   context.CancelFunc
	stopping bool
}

// importItem is a native session on its way in.
type importItem struct {
	id, title string
	// read is set once the preview, or why there is none, is known.
	read     bool
	preview  *workbench.HistoryPreview
	err      error
	distinct bool // the user says it is not one of those suspected
	ends     bool // its first and last messages show
	// importing is set from the start of the import until done, when result
	// tells what became of it.
	importing, done bool
	result          workbench.HistoryImportResult
}

func (s *Shell) openImport(ws model.Workspace) {
	s.closeImport()
	u := &importer{ws: ws, agents: s.wb.Agents(), chosen: map[string]*bool{}}
	for _, a := range u.agents {
		name := a.Name
		if slices.Contains(u.names, name) {
			name += " (" + string(a.Kind) + ")"
		}
		u.names = append(u.names, name)
	}
	u.find = s.wb.DiscoverHistory(s.opts.Wake)
	s.importer = u
}

// closeImport closes the dialog, and cancels what it does. What was imported
// stays.
func (s *Shell) closeImport() {
	u := s.importer
	if u == nil {
		return
	}
	if u.cancel != nil {
		u.cancel()
	}
	u.find.Close()
	s.importer = nil
}

// openImported leaves the dialog for a session, at its end.
func (s *Shell) openImported(id string) {
	s.closeImport()
	if v := s.views[id]; v != nil {
		v.list.ScrollToEnd()
	}
	s.goTo(id, 0, 0)
	if x, ok := s.wb.Session(id); ok && !readOnlyImport(x) {
		s.focusComposer = id
	}
}

func (s *Shell) importDialog(c *ui.Context) {
	u := s.importer
	if u == nil {
		return
	}
	if ws, ok := s.wb.Workspace(u.ws.ID); !ok || ws.Removed {
		s.closeImport()
		return
	}
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(600).Gap(10).Children(func() {
			switch u.page {
			case importReviewing:
				s.importReviewPage(c, u, &open)
			case importEnding:
				s.importResultsPage(c, u, &open)
			default:
				s.importChoosePage(c, u, &open)
			}
		})
	})
	if !open && s.importer == u {
		s.closeImport()
	}
}

// look asks the source chosen for its sessions.
func (u *importer) look() {
	if u.source != u.asked {
		u.canArchive, u.archived = false, false
	}
	u.asked, u.askedArchived = u.source, u.archived
	u.chosen = map[string]*bool{}
	u.find.Select(workbench.HistoryChoice{WorkspaceID: u.ws.ID, Agent: u.agents[u.source-1].Kind, Archived: u.archived})
}

// review goes on to preview the sessions given.
func (u *importer) review(items []*importItem) {
	u.items, u.batch, u.reading, u.page = items, nil, nil, importReviewing
}

func (s *Shell) importChoosePage(c *ui.Context, u *importer, open *bool) {
	t := c.Theme()
	ui.Text(c, locales.ImportTitle(workspaceName(u.ws))).Bold().TextColor(t.Text)
	ui.Text(c, u.ws.Path).FontSize(11).TextColor(t.TextMuted).MaxLines(1).TruncateMiddle()
	ui.Text(c, locales.ImportExplain()).FontSize(12).TextColor(t.TextMuted)
	ui.RadioGroup(c, func() {
		for i, name := range u.names {
			ui.Radio(c, &u.source, i+1, name).Label(locales.ImportFrom(name))
		}
	})
	if u.canArchive {
		ui.Checkbox(c, &u.archived, locales.ImportArchived())
	}
	if u.source > 0 && (u.source != u.asked || u.archived != u.askedArchived) {
		u.look()
	}
	st := u.find.State()
	u.canArchive = u.canArchive || st.Support.Archived
	var picked []*importItem
	if u.asked > 0 {
		picked = s.importCandidates(c, u, st)
		s.importByID(c, u, st)
	}
	n := len(picked)
	ui.Row(c).Gap(6).Children(func() {
		ui.Spacer(c)
		if ui.Button(c, locales.Cancel()).Clicked() {
			*open = false
		}
		if ui.PrimaryButton(c, locales.ImportPreview(n)).Disabled(n == 0).Clicked() && n > 0 {
			u.review(picked)
		}
	})
}

// importCandidates lists what the source has so far, and returns those
// chosen.
func (s *Shell) importCandidates(c *ui.Context, u *importer, st workbench.HistoryState) []*importItem {
	t := c.Theme()
	var picked []*importItem
	if len(st.Candidates) > 0 {
		ui.Scroll(c).Key("candidates").MaxHeight(280).MinWidth(0).Children(func() {
			ui.Column(c).Gap(8).Children(func() {
				for _, x := range st.Candidates {
					if s.importCandidate(c, u, x) {
						picked = append(picked, &importItem{id: x.Session.ID, title: nativeTitle(x.Session)})
					}
				}
			})
		})
	}
	switch {
	case st.Loading:
		ui.Row(c).Key("looking").Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Label(locales.ImportLooking())
			ui.Text(c, locales.ImportLooking()).FontSize(12).TextColor(t.TextMuted)
		})
	case st.Err != nil:
		text := s.say(st.Err)
		if errors.Is(st.Err, agent.ErrHistoryUnsupported) && st.Support.ReadUnsafe {
			text = locales.ImportUnsafe()
		}
		ui.Text(c, text).FontSize(12).TextColor(t.Warning).Selectable()
		ui.Row(c).Gap(6).Children(func() {
			if ui.Button(c, locales.ImportTryAgain()).Clicked() {
				if st.More {
					u.find.More()
				} else {
					u.look()
				}
			}
			if errors.Is(st.Err, agent.ErrNotLoggedIn) && ui.Button(c, locales.GoSignIn()).Clicked() {
				s.closeImport()
				s.openSettings()
				s.settings.tab = agentsTab
			}
		})
	case !st.Support.List:
		ui.Text(c, locales.ImportNoList()).FontSize(12).TextColor(t.TextMuted)
	case st.More:
		ui.Row(c).Children(func() {
			if ui.Button(c, locales.ImportMore()).Clicked() {
				u.find.More()
			}
		})
	case len(st.Candidates) == 0:
		ui.Text(c, locales.ImportEmpty()).FontSize(12).TextColor(t.TextMuted)
	}
	return picked
}

// importCandidate is a row of the list. It reports whether it is chosen.
func (s *Shell) importCandidate(c *ui.Context, u *importer, x workbench.HistoryCandidate) bool {
	t := c.Theme()
	h := x.Session
	on := u.chosen[h.ID]
	if on == nil {
		on = new(bool)
		u.chosen[h.ID] = on
	}
	ui.Column(c).Key(h.ID).Gap(2).MinWidth(0).Children(func() {
		title := nativeTitle(h)
		ui.Checkbox(c, on, title).Label(locales.ImportPick(title, h.ID))
		when := locales.ImportTimeUnknown()
		if !h.ActiveAt.IsZero() {
			when = ago(c.Now(), h.ActiveAt)
		}
		parts := []string{when, shortNativeID(h.ID)}
		if h.Source.Client != "" {
			parts = append(parts, h.Source.Client)
		}
		if h.Archived {
			parts = append(parts, locales.Archived())
		}
		ui.Text(c, strings.Join(parts, " · ")).PaddingStart(24).FontSize(11).TextColor(t.TextMuted).Tooltip(h.ID).MaxLines(1)
		var marks []string
		if h.Activity == agent.HistoryRunning {
			marks = append(marks, locales.ImportRunningMark())
		}
		if len(x.Suspected) > 0 {
			marks = append(marks, locales.ImportSuspectedMark())
		}
		if len(marks) > 0 {
			ui.Text(c, strings.Join(marks, " · ")).PaddingStart(24).FontSize(11).TextColor(t.Warning)
		}
	})
	return *on
}

// importByID takes the ID of a session the list does not have.
func (s *Shell) importByID(c *ui.Context, u *importer, st workbench.HistoryState) {
	if !st.Support.Read {
		return
	}
	ui.Row(c).Key("by-id").Gap(6).AlignItems(ui.Center).Children(func() {
		in := ui.TextInput(c, &u.nativeID).Label(locales.ImportID()).Placeholder(locales.ImportIDHint()).Grow(1).MinWidth(0)
		id := strings.TrimSpace(u.nativeID)
		clicked := ui.Button(c, locales.ImportIDCheck()).Disabled(id == "").Clicked()
		if (clicked || in.Submitted()) && id != "" {
			u.review([]*importItem{{id: id, title: shortNativeID(id)}})
		}
	})
}

// nativeTitle is a native session's title on one line, else its ID in short.
func nativeTitle(h agent.HistorySession) string {
	if title := oneLine(h.Title, 80); title != "" {
		return title
	}
	return shortNativeID(h.ID)
}

// shortNativeID keeps both ends of an ID: those made at about the same time
// may begin alike.
func shortNativeID(id string) string {
	r := []rune(id)
	if len(r) <= 18 {
		return id
	}
	return string(r[:8]) + "…" + string(r[len(r)-8:])
}
