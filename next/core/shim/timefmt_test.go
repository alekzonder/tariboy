package shim

import (
	"testing"
	"time"
)

func TestShimTimeLayout(t *testing.T) {
	at := time.Date(2026, 9, 10, 2, 0, 0, 10, time.FixedZone("x", 3600))
	if got := formatTime(at); got != "2026-09-10T01:00:00.000000010Z" {
		t.Fatalf("formatTime = %q, want %q", got, "2026-09-10T01:00:00.000000010Z")
	}
}

// The daemon sends canonical deadlines, but an older daemon still on the other
// end of the socket sends RFC 3339 with an offset and no fraction.
func TestShimDeadlineAcceptsAnyRFC3339(t *testing.T) {
	t.Parallel()
	want := time.Date(2026, 9, 10, 2, 0, 0, 0, time.UTC)
	for _, in := range []string{
		formatTime(want),
		want.In(time.FixedZone("x", 3600)).Format(time.RFC3339),
		want.Format(time.RFC3339Nano),
	} {
		if got := initialDeadline(Options{HardDeadline: in}); !got.Equal(want) {
			t.Errorf("initialDeadline(%q) = %s", in, got)
		}
		w := newDeadlineWatchdog(time.Time{}, func() {})
		if err := w.Set(in); err != nil {
			t.Errorf("Set(%q): %v", in, err)
		}
		w.Stop()
	}
}
