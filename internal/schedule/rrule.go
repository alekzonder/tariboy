package schedule

import (
	"time"

	"github.com/alekzonder/tariboy/internal/recurrence"
)

func NormalizeRRule(text string, now time.Time, loc *time.Location) (string, error) {
	return recurrence.NormalizeRRule(text, now, loc)
}

func NextRRule(text string, after time.Time, loc *time.Location) (time.Time, bool) {
	return recurrence.NextRRule(text, after, loc)
}
