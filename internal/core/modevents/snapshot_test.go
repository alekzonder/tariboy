package modevents

import (
	"context"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

// An event appended to an emptied log between the reads of one query must not
// make the cursor look expired: the reads share one snapshot.
func TestReadSeesOneSnapshotOfAnEmptiedLog(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	l := New(s)
	for range 3 {
		appendOne(t, s, "agent.created", "a")
	}
	if _, err := s.DB.Exec(`DELETE FROM module_events`); err != nil {
		t.Fatal(err)
	}
	appended := false
	l.afterMin = func() {
		if !appended {
			appended = true
			appendOne(t, s, "agent.created", "b")
		}
	}
	// The log is empty at the first read, so the next seq is 4 and cursor 3 is valid.
	ev, err := l.Read(context.Background(), 3, nil, 10, 0)
	if err != nil {
		t.Fatalf("Read = %v, want no error (spurious cursor_expired)", err)
	}
	if !appended {
		t.Fatal("hook did not run")
	}
	if len(ev) != 0 {
		t.Fatalf("events = %v, want the snapshot without the later append", ev)
	}
	if ev, err := l.Read(context.Background(), 3, nil, 10, 0); err != nil || len(ev) != 1 {
		t.Fatalf("next read = %v, %v, want the appended event", ev, err)
	}
}
