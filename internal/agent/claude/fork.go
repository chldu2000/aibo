package claude

import (
	"errors"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// ForksAtTurns: --resume-session-at ends the context at a message, and
// --fork-session leaves the session it comes from as it is.
func (a *Agent) ForksAtTurns() bool { return true }

// EnforcesReadOnly: Claude Code gives the session no tool that changes
// anything (readOnlyArgs).
func (a *Agent) EnforcesReadOnly() bool { return true }

// forkArgs start a new session from another's, up to a turn's last message.
// --resume-session-at is not in --help; the Agent SDK's resumeSessionAt
// passes it. TestContractFork checks it.
func forkArgs(f agent.ForkPoint) []string {
	return []string{"--resume", f.NativeID, "--resume-session-at", f.Boundary, "--fork-session"}
}

// readOnlyTools are the built-in tools of a read-only session. The shell is
// not among them: what a command changes cannot be told before.
var readOnlyTools = []string{"Read", "Grep", "Glob"}

// readOnlyArgs leave the session only what reads. Not the permission mode
// alone holds it: the other built-in tools are not there, nor other MCP
// servers, skills and hooks; what would be asked is denied (dontAsk).
func readOnlyArgs() []string {
	return []string{
		"--tools", strings.Join(readOnlyTools, ","),
		"--permission-mode", "dontAsk",
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--settings", `{"disableAllHooks":true}`,
	}
}

var errReadOnly = errors.New("the session is read-only")
