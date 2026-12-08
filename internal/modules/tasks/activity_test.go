package tasksmodule

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/store"
)

// TestActivityBoundsParseLikeTheStore pins the module's copy of the time
// helpers to the daemon's store package, which a module may not import.
func TestActivityBoundsParseLikeTheStore(t *testing.T) {
	t.Parallel()
	if storedTimeLayout != store.TimeLayout {
		t.Fatalf("storedTimeLayout = %q, store.TimeLayout = %q", storedTimeLayout, store.TimeLayout)
	}
	for _, in := range []string{
		"2026-07-06T09:00:00Z", "2026-07-06T09:00:00+03:00", "2026-07-06T09:00:00.5-07:30",
		"2026-07-06T09:00:00.123456789Z", "2026-07-06T09:00:00.000000000Z",
		"2026-07-06", "2026-07-06 09:00:00Z", "2026-07-06T09:00:00", "yesterday", " 2026-07-06T09:00:00Z", "",
	} {
		got, gotErr := parseInputTime(in)
		want, wantErr := store.ParseInputTime(in)
		if (gotErr == nil) != (wantErr == nil) || !got.Equal(want) || got.Location() != want.Location() {
			t.Errorf("%q: module %v %v, store %v %v", in, got, gotErr, want, wantErr)
			continue
		}
		if gotErr == nil && formatStoredTime(got) != store.FormatTime(want) {
			t.Errorf("%q: module formats %q, store %q", in, formatStoredTime(got), store.FormatTime(want))
		}
	}
	local := time.Date(2026, 7, 6, 9, 0, 0, 10, time.FixedZone("x", 3600))
	if formatStoredTime(local) != store.FormatTime(local) {
		t.Errorf("format %v: module %q, store %q", local, formatStoredTime(local), store.FormatTime(local))
	}
	if _, _, err := activityBound("not a time"); err == nil || err.Error() != "bad_time: since and until must be RFC 3339 times" {
		t.Errorf("activityBound(bad) = %v", err)
	}
	if tm, s, err := activityBound(""); err != nil || !tm.IsZero() || s != "" {
		t.Errorf("activityBound(\"\") = %v %q %v", tm, s, err)
	}
}
