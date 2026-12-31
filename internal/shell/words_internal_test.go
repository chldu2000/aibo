package shell

import (
	"fmt"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
)

// A session that did not start because its Agent is signed out says so,
// rather than that the Agent did not start.
func TestSaySignedOutAtStart(t *testing.T) {
	err := fmt.Errorf("%w: session/new: %w: ACP -32000: Authentication required", agent.ErrStartFailed, agent.ErrNotLoggedIn)
	s := &Shell{}
	if got := s.say(err); got != locales.ErrNotLoggedIn() {
		t.Errorf("said %q", got)
	}
	if got, want := s.say(&workbench.Failure{Step: workbench.StepStart, Err: err}), withDetail(locales.FailStart(), locales.ErrNotLoggedIn()); got != want {
		t.Errorf("failure said %q, want %q", got, want)
	}
}

// "/word" that was not sent says why, naming the Agent and the word.
func TestSaySlashCommand(t *testing.T) {
	s := &Shell{}
	for _, c := range []struct {
		reason workbench.SlashReason
		want   string
	}{
		{workbench.NotACommand, locales.ErrNotACommand("clear", "Codex")},
		{workbench.CommandsUnknown, locales.ErrCommandsUnknown("Codex", "clear")},
		{workbench.NoCommands, locales.ErrNoCommands("Codex", "clear")},
	} {
		err := fmt.Errorf("send: %w", &workbench.SlashCommandError{Agent: "Codex", Command: "clear", Reason: c.reason})
		if got := s.say(err); got != c.want {
			t.Errorf("reason %v: said %q", c.reason, got)
		}
	}
	if got := locales.ErrNotACommand("clear", "Codex"); got != "“/clear”不是 Codex 的可用命令。想原样发给模型，请在开头加一个空格。" {
		t.Errorf("in Chinese: %q", got)
	}
}

// Without a common version it says what each side has, and which setting
// would do, if any; a fallback that failed, both handshakes.
func TestSayVersion(t *testing.T) {
	s := &Shell{}
	for _, c := range []struct {
		err  agent.VersionError
		want string
	}{
		{agent.VersionError{Requested: 2, Peer: []int{1}}, locales.ErrNoCommonVersion("2", "v1") + "\n" + locales.ErrVersionUseV1()},
		{agent.VersionError{Requested: 1, Peer: []int{2, 3}}, locales.ErrNoCommonVersion("1", "v2, v3") + "\n" + locales.ErrVersionUseV2()},
		{agent.VersionError{Requested: 2}, locales.ErrNoCommonVersion("2", locales.ProtocolPeerNone()) + "\n" + locales.ErrVersionUpdate()},
		{agent.VersionError{Requested: 1, Peer: []int{3}, Before: "refused"}, locales.ErrNoCommonVersion("1", "v3") + "\n" + locales.ErrVersionUpdate() + "\n" + locales.ErrVersionBefore("refused")},
	} {
		if got := s.say(fmt.Errorf("%w: initialize: %w", agent.ErrStartFailed, &c.err)); got != c.want {
			t.Errorf("%+v: said %q, want %q", c.err, got, c.want)
		}
	}
}

// Why a history cannot be read or imported is worded, also where the error
// wraps what the shell words otherwise.
func TestSayHistory(t *testing.T) {
	s := &Shell{}
	for _, c := range []struct {
		err  error
		want string
	}{
		{agent.ErrHistoryUnsupported, locales.ErrHistoryUnsupported()},
		{agent.ErrHistoryNotFound, locales.ErrHistoryNotFound()},
		{agent.ErrHistoryWorkspace, locales.ErrHistoryWorkspace()},
		{agent.ErrHistoryEmpty, locales.ErrHistoryEmpty()},
		{agent.ErrHistoryChanging, locales.ErrHistoryChanging()},
		{agent.ErrHistoryUnreliable, locales.ErrHistoryUnreliable()},
		{agent.ErrHistoryUnsafe, locales.ErrHistoryUnsafe()},
		{fmt.Errorf("%w: thread/read: %w", agent.ErrHistoryInterrupted, agent.ErrClosed), locales.ErrHistoryInterrupted()},
		{workbench.ErrNativeIDForm, locales.ErrNativeIDForm()},
		{workbench.ErrHistoryRunning, locales.ErrHistoryRunning()},
		{workbench.ErrHistorySuspected, locales.ErrHistorySuspected()},
		{workbench.ErrHistoryStale, locales.ErrHistoryStale()},
		{workbench.ErrImportedReadOnly, locales.ErrImportedReadOnly()},
		{&workbench.HistoryManagedError{SessionID: "s"}, locales.ErrHistoryManaged()},
		{workbench.ErrHistoryRewritten, locales.ErrHistoryRewritten()},
		{workbench.ErrHistoryShortened, locales.ErrHistoryShortened()},
		{workbench.ErrHistoryRules, locales.ErrHistoryRules()},
		{workbench.ErrHistoryUnlocated, locales.ErrHistoryUnlocated()},
		{workbench.ErrHistoryUnbound, locales.ErrHistoryUnbound()},
		{&workbench.HistoryHeldError{Check: &workbench.HistoryCheck{Outcome: workbench.HistoryAdded}}, locales.ErrHeldAdded()},
		{&workbench.Failure{Step: workbench.StepStart, Err: &workbench.HistoryHeldError{Check: &workbench.HistoryCheck{Outcome: workbench.HistoryConflict, Err: workbench.ErrHistoryShortened}}},
			withDetail(locales.ErrHeldConflict(), locales.ErrHistoryShortened())},
		{&workbench.HistoryHeldError{Check: &workbench.HistoryCheck{Outcome: workbench.HistoryUnreadable, Err: agent.ErrHistoryNotFound}},
			withDetail(locales.ErrHeldUnreadable(), locales.ErrHistoryNotFound())},
	} {
		if got := s.say(fmt.Errorf("history: %w", c.err)); got != c.want {
			t.Errorf("%v: said %q, want %q", c.err, got, c.want)
		}
	}
}

// A command given no choice names the control to choose with.
func TestSayPick(t *testing.T) {
	s := &Shell{}
	if got := s.say(&workbench.PickError{Control: agent.ByEffort}); got != locales.ErrPickModel() {
		t.Errorf("effort: %q", got)
	}
	if got := s.say(&workbench.PickError{Control: agent.ByMode}); got != locales.ErrPickMode() {
		t.Errorf("mode: %q", got)
	}
}
