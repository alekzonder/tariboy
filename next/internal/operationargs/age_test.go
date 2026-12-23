package operationargs

import (
	"testing"
	"time"
)

func TestParseAge(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"": 0, "7d": 7 * 24 * time.Hour, "168h": 7 * 24 * time.Hour,
		"65535d": 65535 * 24 * time.Hour, "1h30m": 90 * time.Minute, "0.5s": 500 * time.Millisecond,
	} {
		if got, err := ParseAge(s); err != nil || got != want {
			t.Errorf("ParseAge(%q) = %v, %v, want %v", s, got, err, want)
		}
	}
	for _, s := range []string{"0d", "0s", "-1h", "1", "1.2d", "65536d", "999999999d", "1d1h"} {
		if _, err := ParseAge(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
