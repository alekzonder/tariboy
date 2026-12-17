package taskwire

import "testing"

func TestFenceFor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text string
		min  int
		want string
	}{
		{"plain", 3, "```"},
		{"a ```` b", 3, "`````"},
		{"`x` and ``y``", 1, "```"},
		{"none", 1, "`"},
	} {
		if got := FenceFor(tc.text, tc.min); got != tc.want {
			t.Errorf("FenceFor(%q, %d) = %q, want %q", tc.text, tc.min, got, tc.want)
		}
	}
}
