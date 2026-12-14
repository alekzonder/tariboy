package imagecontract

import "testing"

func TestValidName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"a", "0", "-", "_", "...", ".hidden", "a..b", "team-2.a_b"} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false", name)
		}
	}
	for _, name := range []string{"", ".", "..", "Bad", "a/b", "a\\b", "a\x00b", "a b", "a:tag", "1.2.3+meta"} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true", name)
		}
	}
}
