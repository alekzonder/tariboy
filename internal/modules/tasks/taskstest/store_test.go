package taskstest

import (
	"path/filepath"
	"testing"
)

func TestPrivateStore(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	st := OpenAt(t, path)
	if st.DB.Stats().MaxOpenConnections != 1 {
		t.Fatal("expected a single writer")
	}
	if _, err := st.DB.Exec("INSERT INTO task_event_cursor VALUES('test',1)"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenAt(t, path)
	var seq int
	if err := reopened.Reader().QueryRow("SELECT seq FROM task_event_cursor WHERE name='test'").Scan(&seq); err != nil || seq != 1 {
		t.Fatalf("cursor = %d, %v", seq, err)
	}
	if _, err := reopened.Reader().Exec("DELETE FROM task_event_cursor"); err == nil {
		t.Fatal("reader accepted a write")
	}
	var count int
	if err := reopened.Reader().QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('agents','mail','ai_requests','module_events')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("core objects = %d, %v", count, err)
	}
}
