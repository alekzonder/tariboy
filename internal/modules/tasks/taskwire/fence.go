package taskwire

import "strings"

// FenceFor returns a run of backticks longer than any backtick run in text and
// at least minLen long: a code fence (minLen 3) or a code span delimiter
// (minLen 1) that nothing inside text can close.
func FenceFor(text string, minLen int) string {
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
