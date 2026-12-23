package thread

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func TestThreadList(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	save := func(id, cwd, run, status string) {
		t.Helper()
		m := Metadata{ID: id, Config: Config{CWD: cwd}, RunID: run, Status: status}
		if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, m) }); err != nil {
			t.Fatal(err)
		}
	}
	check := func(cwd string, active bool, want ...string) {
		t.Helper()
		list, err := s.List(ctx, cwd, active)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range list {
			ids = append(ids, m.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("List(%q,%v) = %v, want %v", cwd, active, ids, want)
		}
	}
	save("a", "/one", "", "new")
	save("b", "/one", "r1", "ready")
	save("c", "/two", "r2", "ready")
	check("", false, "c", "b", "a")
	check("/one", false, "b", "a")
	check("", true, "c", "b")
	check("/one", true, "b")
	save("b", "/two", "", "unloaded")
	check("/one", false, "a")
	check("/two", true, "c")
	save("c", "/two", "", "removed")
	check("", true)
	if _, err := s.Get(ctx, "c"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
