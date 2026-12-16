package tasks

import (
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"
)

// Bounds and quoting for untrusted text the daemon shows an agent or the
// customer: the Goal block and the pause comment share them.

// CutMarker ends a value that was cut to its bound.
const CutMarker = "… (cut)"

// CodeSpan renders one line of untrusted text as a Markdown code span. Text
// that starts or ends with a backtick is padded with a space on both sides,
// which Markdown strips again; empty text becomes a span of one space.
func CodeSpan(text string) string {
	fence := taskwire.FenceFor(text, 1)
	switch {
	case text == "":
		text = " "
	case strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`"):
		text = " " + text + " "
	}
	return fence + text + fence
}

// CutBytes cuts s to at most n bytes on a rune boundary and reports whether
// it cut anything.
func CutBytes(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// CutRunes cuts s to at most n runes and reports whether it cut anything.
func CutRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i], true
		}
		count++
	}
	return s, false
}
