package version

import (
	"regexp"
	"testing"
)

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func TestUserAgent(t *testing.T) {
	if !versionPattern.MatchString(Version) {
		t.Fatalf("Version = %q, want numeric MAJOR.MINOR.PATCH with an optional prerelease suffix", Version)
	}
	if got, want := UserAgent(), "tariboy/"+Version; got != want {
		t.Fatalf("UserAgent() = %q, want %q", got, want)
	}
}

func TestBuildDisplay(t *testing.T) {
	for _, tt := range []struct {
		channel string
		dirty   bool
		want    string
	}{
		{"source", false, "1.2.3 (source 01234567)"},
		{"release", false, "1.2.3"},
		{"dev", true, "1.2.3 (dev 01234567-dirty)"},
		{"", false, "1.2.3"},
	} {
		b := Build{Channel: tt.channel, Revision: "0123456789abcdef0123456789abcdef01234567", Dirty: tt.dirty}
		if got := b.Display("1.2.3"); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
