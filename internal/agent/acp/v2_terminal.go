package acp

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// maxTerminal bounds the text kept of a terminal, as the workbench bounds a
// tool's output.
const maxTerminal = 1 << 20

// terminal is a display terminal of the Agent's (ACP v2), as a transcript.
// Its bytes come in pieces that can end within a character or an escape
// sequence, so what is not whole yet waits for the next.
type terminal struct {
	text   strings.Builder
	rest   []byte // of a character not whole
	escape escapeState
	cr     bool // a carriage return, which may be of a CR LF
	exited bool
	code   *int
}

type escapeState int

const (
	noEscape   escapeState = iota
	escapeOpen             // after ESC
	escapeCSI              // ESC [, up to a final byte
	escapeText             // ESC ] and the like, up to BEL or ESC \
	escapeEnd              // ESC within escapeText
)

func (t *terminal) told() string { return t.text.String() }

// write takes bytes of output and returns the text they add: escape
// sequences and control characters left out, and a lone carriage return,
// which goes back over the line, as a new line.
func (t *terminal) write(data []byte) string {
	plain := t.rest
	for _, b := range data {
		if t.escaped(b) {
			continue
		}
		if t.cr && b != '\r' {
			t.cr = false
			if b != '\n' {
				plain = append(plain, '\n')
			}
		}
		switch {
		case b == 0x1b:
			t.escape = escapeOpen
		case b == '\r':
			t.cr = true
		case b == '\n' || b == '\t' || b >= 0x20 && b != 0x7f:
			plain = append(plain, b)
		}
	}
	whole := len(plain)
	for i := 1; i <= min(utf8.UTFMax, len(plain)); i++ {
		if at := len(plain) - i; utf8.RuneStart(plain[at]) {
			if !utf8.FullRune(plain[at:]) {
				whole = at
			}
			break
		}
	}
	more := strings.ToValidUTF8(string(plain[:whole]), "\uFFFD")
	t.rest = slices.Clone(plain[whole:])
	if room := max(maxTerminal-t.text.Len(), 0); len(more) > room {
		more = strings.ToValidUTF8(more[:room], "")
	}
	t.text.WriteString(more)
	return more
}

// escaped takes b as part of an escape sequence, when it is of one.
func (t *terminal) escaped(b byte) bool {
	switch t.escape {
	case noEscape:
		return false
	case escapeOpen:
		switch {
		case b == '[':
			t.escape = escapeCSI
		case strings.IndexByte("]PX^_", b) >= 0:
			t.escape = escapeText
		case b < 0x20 || b > 0x2f: // the bytes between come before a final one
			t.escape = noEscape
		}
	case escapeCSI:
		if b >= 0x40 && b <= 0x7e {
			t.escape = noEscape
		}
	case escapeText:
		switch b {
		case 0x07:
			t.escape = noEscape
		case 0x1b:
			t.escape = escapeEnd
		}
	case escapeEnd:
		t.escape = escapeText
		if b == '\\' {
			t.escape = noEscape
		}
	}
	return true
}
