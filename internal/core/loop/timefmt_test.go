package loop

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/store"
)

// Live events carry the stored format, converted to UTC.
func TestManagerEventTimesAreCanonical(t *testing.T) {
	t.Parallel()
	m, _, _, _ := newManager(t, &fakeRunner{})
	at := time.Date(2026, 9, 10, 4, 0, 0, 10, time.FixedZone("x", 7200))
	m.cfg.Clock = func() time.Time { return at }
	var got []events.Event
	m.cfg.Emit = func(e events.Event) { got = append(got, e) }
	m.emitState("worker")
	if len(got) != 1 || got[0].Time != store.FormatTime(at) {
		t.Fatalf("events = %+v, want time %q", got, store.FormatTime(at))
	}
}

// messageAge reads the canonical stored time.
func TestMessageAgeReadsCanonicalTS(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 10, 2, 1, 30, 0, time.UTC)
	if d, ok := messageAge(store.FormatTime(now.Add(-90*time.Second)), now); !ok || d != 90*time.Second {
		t.Fatalf("age = %s ok=%v", d, ok)
	}
}
