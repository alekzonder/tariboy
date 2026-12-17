package modkit

import (
	"fmt"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestFormatTimeEqualsStoreFormatTime(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("x", 3*3600)
	for _, tm := range []time.Time{
		time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 10, 0, 0, 10, time.UTC),
		time.Date(2026, 12, 8, 13, 0, 0, 123456789, zone),
		{},
	} {
		if got, want := modkit.FormatTime(tm), store.FormatTime(tm); got != want {
			t.Errorf("FormatTime(%v) = %q, store = %q", tm, got, want)
		}
	}
	if modproto.TimeLayout != store.TimeLayout {
		t.Errorf("modproto.TimeLayout = %q, store.TimeLayout = %q", modproto.TimeLayout, store.TimeLayout)
	}
}

func TestTimeHelpersMatchStore(t *testing.T) {
	t.Parallel()
	const earlier = "2026-07-06T09:00:00.000000010Z"
	const later = "2026-07-06T09:00:00.000000011Z"
	for _, in := range []string{
		earlier, later, "2026-07-06T09:00:00.00000001Z",
		"2026-07-06T09:00:00Z", "2026-07-06T09:00:00+03:00", "2026-07-06T09:00:00.5-07:30",
		"2026-07-06T09:00:00.123456789Z", "2026-07-06T09:00:00.000000000Z",
		"2026-09-03T12:00:00.123Z", "2026-09-03T12:00:00.123456789+01:00", "2026-02-30T12:00:00.123456789Z",
		"2026-07-06", "2026-07-06 09:00:00Z", "2026-07-06T09:00:00", "yesterday", " 2026-07-06T09:00:00Z", "",
	} {
		got, err := modkit.ParseStoredTime(in)
		want, wantErr := store.ParseTime(in)
		if got != want || got.Location() != time.UTC || fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("ParseStoredTime(%q) = %v, %v, want %v, %v", in, got, err, want, wantErr)
		}
		got, err = modkit.ParseInputTime(in)
		want, wantErr = store.ParseInputTime(in)
		if got != want || got.Location() != time.UTC || fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("ParseInputTime(%q) = %v, %v, want %v, %v", in, got, err, want, wantErr)
		}
		value, ok := modkit.NormalizeTimeValue(in)
		expected, wantOK := store.NormalizeTimeValue(in)
		if value != expected || ok != wantOK {
			t.Errorf("NormalizeTimeValue(%q) = %q, %t, want %q, %t", in, value, ok, expected, wantOK)
		}
	}
	a, _ := modkit.ParseStoredTime(earlier)
	b, _ := modkit.ParseStoredTime(later)
	if b.Sub(a) != time.Nanosecond || modkit.FormatTime(a) >= modkit.FormatTime(b) {
		t.Errorf("lost nanosecond ordering of %v and %v", a, b)
	}
}
