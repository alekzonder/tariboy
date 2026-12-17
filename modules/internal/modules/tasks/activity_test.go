package tasksmodule

import "testing"

func TestActivityBound(t *testing.T) {
	t.Parallel()
	if s, err := activityBound("2026-07-06T09:00:00.00000001+01:00"); err != nil || s != "2026-07-06T08:00:00.000000010Z" {
		t.Errorf("activityBound(offset) = %q %v", s, err)
	}
	if _, err := activityBound("not a time"); err == nil || err.Error() != "bad_time: since and until must be RFC 3339 times" {
		t.Errorf("activityBound(bad) = %v", err)
	}
	if s, err := activityBound(""); err != nil || s != "" {
		t.Errorf("activityBound(\"\") = %q %v", s, err)
	}
}
