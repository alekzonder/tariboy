package tasks

import "testing"

// TestEventCursorStartsAtZeroAndKeepsTheLastSave: a cursor never saved is 0;
// a saved one reads back, each name on its own.
func TestEventCursorStartsAtZeroAndKeepsTheLastSave(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if seq, err := svc.EventCursor("budget"); err != nil || seq != 0 {
		t.Fatalf("a new cursor = %d, %v; want 0", seq, err)
	}
	for _, seq := range []int64{7, 9} {
		if err := svc.SaveEventCursor("budget", seq); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.SaveEventCursor("other", 3); err != nil {
		t.Fatal(err)
	}
	if seq, err := svc.EventCursor("budget"); err != nil || seq != 9 {
		t.Fatalf("budget = %d, %v; want 9", seq, err)
	}
	if seq, err := svc.EventCursor("other"); err != nil || seq != 3 {
		t.Fatalf("other = %d, %v; want 3", seq, err)
	}
}
