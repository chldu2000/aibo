package shell

import (
	"fmt"
	"slices"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// What an imported session shows of its import: where it came from, up to
// where it was imported, what is missing, and that it can only be read.

// Markers of the shell's own in an imported session: where an import ended,
// and where something is missing. Their Trigger is what they say.
const (
	importMark    model.MarkerKind = "import"
	importGapMark model.MarkerKind = "import gap"
)

// importGapLines is how many gaps are told one by one before the others are
// counted.
const importGapLines = 5

// importNotes are a session's, or why they could not be read.
type importNotes struct {
	model.ImportNotes
	err error
}

// readOnlyImport reports whether the session was imported to be read only.
// The ReadOnly of a side conversation, which is sent to, is another matter.
func readOnlyImport(x model.Session) bool { return x.Import != nil && x.ReadOnly }

// importNotes reads the notes of an imported session once, until it changes
// (apply).
func (s *Shell) importNotes(x model.Session, v *sessionView) importNotes {
	if v.imported == nil {
		notes, err := s.wb.ImportNotes(x.ID)
		v.imported = &importNotes{notes, err}
	}
	return *v.imported
}

// importMarkers are where an imported session misses something, one marker
// for each place, and where what was imported ends.
func (s *Shell) importMarkers(x model.Session, v *sessionView) []model.Marker {
	if x.Import == nil {
		return nil
	}
	notes := s.importNotes(x, v)
	var out []model.Marker
	for rest := notes.Gaps; len(rest) > 0; {
		first := rest[0]
		n := slices.IndexFunc(rest, func(g model.ImportGap) bool { return g.AfterSeq != first.AfterSeq })
		if n < 0 {
			n = len(rest)
		}
		text := gapLine(first)
		if n > 1 {
			text += " · " + locales.ImportMoreGaps(n-1)
		}
		out = append(out, model.Marker{Kind: importGapMark, AfterSeq: first.AfterSeq, Trigger: text})
		rest = rest[n:]
	}
	for _, sp := range notes.Spans {
		out = append(out, model.Marker{Kind: importMark, AfterSeq: sp.To, Trigger: locales.ImportedBoundary(s.agentName(x.Import.Source.Agent), importTime(sp.At))})
	}
	return out
}

func importTime(at time.Time) string { return at.Local().Format("2006-01-02 15:04") }

// gapLine says what is missing, and where.
func gapLine(g model.ImportGap) string {
	what := locales.ImportGapUnnamed()
	switch {
	case g.Kind == agent.HistoryGapCompacted:
		what = locales.ImportGapCompacted()
	case g.Kind == agent.HistoryGapUnavailable:
		what = locales.ImportGapUnavailable()
	case g.Native != "":
		what = locales.ImportGapUnknown(g.Native)
	}
	if g.AfterSeq == 0 {
		return locales.ImportGapStart(what)
	}
	return locales.ImportGapAfter(fmt.Sprint(g.AfterSeq), what)
}

// importGaps lists what is known to be missing, the first few one by one.
func importGaps(c *ui.Context, gaps []model.ImportGap) {
	t := c.Theme()
	if len(gaps) == 0 {
		ui.Text(c, locales.ImportNoGaps()).FontSize(12).TextColor(t.TextMuted)
		return
	}
	for i, g := range gaps[:min(len(gaps), importGapLines)] {
		ui.Text(c, gapLine(g)).Key(i).FontSize(12).TextColor(t.Warning).Selectable()
	}
	if more := len(gaps) - importGapLines; more > 0 {
		ui.Text(c, locales.ImportMoreGaps(more)).FontSize(12).TextColor(t.Warning)
	}
}

// attachmentName is what an attachment is called, which a source may not
// tell.
func attachmentName(a model.Attachment) string {
	if a.Name == "" {
		return locales.AttachmentUnnamed()
	}
	return a.Name
}

// missingAttachment stands for an attachment that was not imported.
func missingAttachment(c *ui.Context, a model.Attachment) {
	t := c.Theme()
	ui.Row(c).Key("a"+a.File).Gap(6).Padding(5, 8).Radius(8).AlignItems(ui.Center).BorderWidth(1).BorderColor(t.Border).Children(func() {
		icon(c, "photo").Size(12).Color(t.TextMuted)
		ui.Text(c, locales.AttachmentMissing(attachmentName(a))).FontSize(12).TextColor(t.TextMuted)
	})
}

// importedNote takes the composer's place in a session that can only be
// read.
func (s *Shell) importedNote(c *ui.Context, id string) {
	if s.focusComposer == id {
		s.focusComposer = "" // there is none
	}
	t := c.Theme()
	ui.Row(c).Key("imported-note").Gap(8).Padding(12, 14).Radius(18).AlignItems(ui.Center).Material(glass.Glass{}).Children(func() {
		icon(c, "eye").Size(14).Color(t.TextMuted)
		ui.Text(c, locales.ImportedNote()).FontSize(12).TextColor(t.Text).Grow(1).Shrink(1).MinWidth(0)
	})
}

// detailsImport is where an imported session came from, in the details.
func (s *Shell) detailsImport(c *ui.Context, x model.Session) {
	im := x.Import
	if im == nil {
		return
	}
	t := c.Theme()
	text := func(s string) { ui.Text(c, s).FontSize(12).TextColor(t.Text).Selectable() }
	section(c, locales.DetailsImport(), func(kv func(string, func())) {
		kv(locales.DetailImportSource(), func() {
			source := s.agentName(im.Source.Agent)
			if im.Source.Client != "" {
				source += " · " + im.Source.Client
			}
			text(source)
			// A snapshot has no native session of its own to show.
			if im.NativeID != "" && !slices.Contains(x.NativeIDs, im.NativeID) {
				ui.Text(c, im.NativeID).Font("Menlo").FontSize(11).TextColor(t.TextMuted).MaxLines(1).TruncateMiddle().Tooltip(im.NativeID).MinWidth(0)
			}
		})
		kv(locales.DetailImportAt(), func() { text(importTime(im.At)) })
		if im.Title != "" {
			kv(locales.DetailImportTitle(), func() { text(im.Title) })
		}
		if !im.ActiveAt.IsZero() {
			kv(locales.DetailImportActive(), func() { text(importTime(im.ActiveAt)) })
		}
		kv(locales.DetailImportGaps(), func() {
			notes := s.importNotes(x, s.view(x.ID))
			if notes.err != nil {
				ui.Text(c, withDetail(locales.ImportGapsUnread(), s.say(notes.err))).FontSize(12).TextColor(t.Warning).Selectable()
				return
			}
			importGaps(c, notes.Gaps)
		})
	})
}

// takesDraft reports whether an attachment can be sent again: one that was
// not imported cannot.
func takesDraft(a model.Attachment) bool { return !workbench.AttachmentUnavailable(a) }
