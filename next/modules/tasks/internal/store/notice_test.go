package store

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFitMention(t *testing.T) {
	d := Delivery{Subject: "DEV-1 " + strings.Repeat("題", 25), Text: "DEV-1 comment #24 by alice:\n" + strings.Repeat("é", 80)}
	for _, limit := range []int{64, 71, 128} {
		subject, body := d.FitMention(limit)
		if len(subject)+len(body) > limit || !utf8.ValidString(subject+body) ||
			!strings.HasPrefix(subject, "DEV-1 ") || !strings.HasPrefix(body, "DEV-1 comment #24") ||
			!strings.HasSuffix(subject, "...") || !strings.HasSuffix(body, "...") {
			t.Errorf("limit %d: %q, %q", limit, subject, body)
		}
	}
	if subject, body := d.FitMention(63); subject != "" || body != d.Text {
		t.Fatalf("below minimum: %q, %q", subject, body)
	}
}
