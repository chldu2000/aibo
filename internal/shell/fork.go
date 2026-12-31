package shell

import (
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Forking a session after a turn, and sending a message again, changed,
// from before its turn (workbench.ForkFrom, EditResend).

// branches are where session id can be forked, read again after it changed.
func (s *Shell) branches(id string, v *sessionView) workbench.Branches {
	if v.branches == nil {
		b, err := s.wb.Branches(id)
		if err != nil {
			s.notice = s.say(err)
		}
		v.branches = &b
	}
	return *v.branches
}

// forgetBranches has the branches read again after a change. Only more of a
// reply makes no difference to them.
func (s *Shell) forgetBranches(c workbench.Change) {
	if streamingReply(c.Message) {
		return
	}
	for id, v := range s.views {
		if c.SessionID == "" || c.SessionID == id {
			v.branches = nil
		}
	}
}

// branchActions are a message's actions that make a new session, to go on
// from the end of the turn it ends, or to send it again from before its own;
// and the one that takes this session back to there (rollback.go). What
// cannot be done says why.
func (s *Shell) branchActions(c *ui.Context, x model.Session, v *sessionView, m model.Message) {
	b, seq := s.branches(x.ID, v), fmt.Sprint(m.Seq)
	offer := func(symbol, label string, err error) bool {
		if err != nil {
			iconButton(c, symbol, withDetail(label, s.say(err))).Opacity(0.4)
			return false
		}
		return iconButton(c, symbol, label).Clicked()
	}
	if err, ok := b.Fork[m.Seq]; ok && offer("arrow.triangle.branch", locales.ForkFrom(seq), err) {
		s.forkFrom(x, m.Seq)
	}
	if err, ok := b.Back[m.Seq]; ok && offer("arrow.counterclockwise", locales.RollbackTo(seq), err) {
		s.openRollback(x, m, false)
	}
	// The new session shows in the main window, whose composer a session's
	// own window cannot fill.
	if s.opts.Only != "" {
		return
	}
	if err, ok := b.Edit[m.Seq]; ok && offer("pencil", locales.EditResend(seq), err) {
		s.editResend(x, m)
	}
}

func (s *Shell) forkFrom(x model.Session, seq int) {
	y, err := s.wb.ForkFrom(x.ID, seq, locales.ForkTitle(sessionTitle(x)))
	if err != nil {
		s.notice = s.failed(locales.ForkFailed, err)
		return
	}
	s.goTo(y.ID, 0, 0)
	if s.opts.Only == "" {
		s.focusComposer = y.ID
	}
}

// editResend opens the new session with the message m in its composer.
func (s *Shell) editResend(x model.Session, m model.Message) {
	y, o, err := s.wb.EditResend(x.ID, m.Seq, locales.ForkTitle(sessionTitle(x)))
	if err != nil {
		s.notice = s.failed(locales.ForkFailed, err)
		return
	}
	s.goTo(y.ID, 0, 0)
	v := s.view(y.ID)
	v.draft, v.mentions, v.attachments = o.Text, o.Mentions, o.Attachments
	if o.Command != "" {
		v.command = &agent.Command{Name: o.Command}
		if m.Command != nil {
			v.command.Description = m.Command.Description
		}
	}
	v.typed, v.caretEnd = v.draft, true
	s.focusComposer = y.ID
}

// originMark is a marker of the shell's own, where a session leaves the one
// it came from; its Trigger is what it says.
const originMark model.MarkerKind = "origin"

// originMarker is the marker of a session with an origin. A fork has the
// messages up to there; a side conversation begins there.
func (s *Shell) originMarker(x model.Session) (model.Marker, bool) {
	if x.Origin == nil {
		return model.Marker{}, false
	}
	mk := model.Marker{Kind: originMark, Trigger: s.originWords(x)}
	if x.Origin.Kind == model.Forked {
		mk.AfterSeq = x.Origin.Seq
	}
	return mk, true
}

// originTitle is the title of the session x came from, as it is now, or was
// if that is gone.
func (s *Shell) originTitle(x model.Session) string {
	if src, ok := s.wb.Session(x.Origin.SessionID); ok {
		return sessionTitle(src)
	}
	return sessionTitle(model.Session{Title: x.Origin.Title})
}

// originWords says where a session came from, and of a fork, that it shares
// the files with that session.
func (s *Shell) originWords(x model.Session) string {
	title, seq := s.originTitle(x), fmt.Sprint(x.Origin.Seq)
	switch {
	case x.Origin.Kind == model.Side:
		return locales.OriginSide(title, seq)
	case x.Origin.Seq == 0:
		return locales.OriginStart(title) + " " + locales.ForkShares()
	}
	return locales.OriginFork(title, seq) + " " + locales.ForkShares()
}

// detailsOrigin is the origin in the details, with the way back to it.
func (s *Shell) detailsOrigin(c *ui.Context, x model.Session) {
	ui.Text(c, s.originWords(x)).FontSize(12).TextColor(c.Theme().Text).Selectable()
	if _, ok := s.wb.Session(x.Origin.SessionID); ok && ui.Button(c, locales.ShowOrigin()).Clicked() {
		s.goTo(x.Origin.SessionID, x.Origin.Seq, x.Origin.Seq)
	}
}
