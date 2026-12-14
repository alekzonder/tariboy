package loop

import (
	"strings"
	"unicode/utf8"
)

// Bounds and quoting for untrusted text the loop writes into an agent's
// instant block.

// fenceFor returns a run of backticks longer than any backtick run in text
// and at least minLen long: a code fence (minLen 3) or a code span delimiter
// (minLen 1) that nothing inside text can close.
func fenceFor(text string, minLen int) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(minLen, longest+1))
}

// cutRunes cuts s to at most n runes and reports whether it cut anything.
func cutRunes(s string, n int) (string, bool) {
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
