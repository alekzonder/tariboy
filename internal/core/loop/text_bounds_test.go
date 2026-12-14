package loop

import "testing"

// Copied from internal/modules/tasks/tasks/text_bounds_test.go for the loop's own copies.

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
		if got := fenceFor(tc.text, tc.min); got != tc.want {
			t.Errorf("fenceFor(%q, %d) = %q, want %q", tc.text, tc.min, got, tc.want)
		}
	}
}

func TestCutRunes(t *testing.T) {
	t.Parallel()
	if got, cut := cutRunes("жжж", 2); got != "жж" || !cut {
		t.Fatalf("cutRunes = %q, %v", got, cut)
	}
	if got, cut := cutRunes("жж", 2); got != "жж" || cut {
		t.Fatalf("cutRunes at the limit = %q, %v", got, cut)
	}
}
