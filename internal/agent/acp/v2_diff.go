package acp

import (
	"strconv"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// diffChange is a file an ACP v2 diff changes.
type diffChange struct{ Operation, Path, OldPath string }

// diffChanges are the files of a diff, each with its part of the git patch,
// when one came. The paths are those of the changes, as the protocol asks,
// and find the part.
func diffChanges(changes []diffChange, patch string) []agent.FileChange {
	hunks := patchHunks(patch)
	var out []agent.FileChange
	for _, c := range changes {
		if c.Path == "" {
			continue
		}
		ch := agent.FileChange{Path: c.Path, Kind: agent.FileModified}
		from, to := "a/"+c.Path, "b/"+c.Path
		switch c.Operation {
		case "add":
			ch.Kind, from = agent.FileAdded, "/dev/null"
		case "copy":
			// A new file; the one copied is as it was.
			ch.Kind = agent.FileAdded
			if c.OldPath != "" {
				from = "a/" + c.OldPath
			}
		case "delete":
			ch.Kind, to = agent.FileDeleted, "/dev/null"
		case "move":
			if c.OldPath != "" {
				ch.Path, ch.Kind, ch.MovedTo = c.OldPath, agent.FileMoved, c.Path
				from = "a/" + c.OldPath
			}
		}
		if h := hunks[c.Path]; h != "" {
			ch.Patch = "--- " + from + "\n+++ " + to + "\n" + h
		}
		out = append(out, ch)
	}
	return out
}

// patchHunks are the hunks of a git patch by file: its new path, or the old
// one of a file deleted. A file without hunks, as one moved unchanged, is
// left out.
func patchHunks(patch string) map[string]string {
	out := map[string]string{}
	var old, path string
	var hunks strings.Builder
	flush := func() {
		if path != "" && hunks.Len() > 0 {
			out[path] = hunks.String()
		}
		old, path = "", ""
		hunks.Reset()
	}
	oldLeft, newLeft := 0, 0 // the lines the hunk still has to come
	for line := range strings.Lines(patch) {
		if !strings.HasSuffix(line, "\n") {
			line += "\n"
		}
		switch {
		case oldLeft > 0 || newLeft > 0:
			// A line of the file, whatever it reads like.
			hunks.WriteString(line)
			switch line[0] {
			case '+':
				newLeft--
			case '-':
				oldLeft--
			case '\\': // "\ No newline at end of file" is no line
			default:
				oldLeft--
				newLeft--
			}
		case strings.HasPrefix(line, "diff --git "):
			flush()
		case strings.HasPrefix(line, "--- "):
			old = patchPath(line[4:])
		case strings.HasPrefix(line, "+++ "):
			if path = patchPath(line[4:]); path == "/dev/null" {
				path = old
			}
		case strings.HasPrefix(line, "@@ "):
			oldLeft, newLeft = hunkLines(line)
			hunks.WriteString(line)
		case strings.HasPrefix(line, `\`):
			hunks.WriteString(line)
		}
	}
	flush()
	return out
}

// patchPath is the path of a "---" or "+++" line, which git quotes when it
// has unusual characters, and ends with a tab when it has spaces.
func patchPath(s string) string {
	s, _, _ = strings.Cut(strings.TrimRight(s, "\r\n"), "\t")
	if strings.HasPrefix(s, `"`) {
		// Git's escapes, the octal ones too, are Go's.
		if p, err := strconv.Unquote(s); err == nil {
			return p
		}
	}
	return s
}

// hunkLines are the counts of a hunk's header, as "@@ -1,3 +1,4 @@", 1 when
// left out.
func hunkLines(header string) (old, new int) {
	count := func(span string) int {
		_, n, ok := strings.Cut(span, ",")
		if !ok {
			return 1
		}
		v, _ := strconv.Atoi(n)
		return v
	}
	if f := strings.Fields(header); len(f) >= 3 {
		return count(f[1]), count(f[2])
	}
	return 0, 0
}
