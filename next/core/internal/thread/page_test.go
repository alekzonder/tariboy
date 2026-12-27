package thread

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func TestPage(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	s := New(db.DB)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	save := func(id, cwd, title, native string, ns int) {
		t.Helper()
		m := Metadata{ID: id, Config: Config{CWD: cwd, Title: title}, NativeTitle: native, UpdatedAt: base.Add(time.Duration(ns))}
		if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, m) }); err != nil {
			t.Fatal(err)
		}
	}
	save("z", "/old", "%_", "", 0)
	save("b", "/two", "", "Мой FINDING", 100000000)
	save("a", "/one", "find tasks", "", 100000000)
	save("c", "/two", "third", "", 100000001)
	save("d", "/find", "fourth", "", 100000002)
	save("e", "/last", "fifth", "", 200000000)
	for _, other := range []Metadata{
		{ID: "agent", Agent: "worker", Config: Config{CWD: "/agent", ExecutionMode: "session"}},
		{ID: "process", Config: Config{CWD: "/process", ExecutionMode: "exec"}},
		{ID: "terminal", Config: Config{CWD: "/terminal", ExecutionMode: "tmux"}},
	} {
		other.Status = "permission"
		other.RunID = other.ID
		other.UpdatedAt = base.Add(time.Hour)
		if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, other) }); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := s.AwaitingApproval(ctx); err != nil || len(pending) != 0 {
		t.Fatal("unrelated threads in session approvals", pending, err)
	}
	check := func(p PageParams, want []string, total, offset, rank int) {
		t.Helper()
		page, err := s.Page(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		if !slices.Equal(ids, want) || page.Total != total || page.Offset != offset || page.Rank != rank || !slices.Equal(page.Projects, []string{"/last", "/find", "/two", "/one"}) {
			t.Fatalf("%+v => %v, %+v", p, ids, page)
		}
	}
	check(PageParams{}, []string{"e", "d", "c", "a", "b", "z"}, 6, 0, 0)
	check(PageParams{Offset: 2, Limit: 2}, []string{"c", "a"}, 6, 2, 0)
	check(PageParams{Offset: 6}, nil, 6, 6, 0)
	check(PageParams{Query: "fiND"}, []string{"a", "b"}, 2, 0, 0)
	check(PageParams{Query: "мой"}, []string{"b"}, 1, 0, 0)
	check(PageParams{Query: "%_"}, []string{"z"}, 1, 0, 0)
	p := PageParams{AnchorTime: base.Add(100000000).Format(time.RFC3339Nano), AnchorID: "a", Limit: 2}
	check(p, []string{"d", "c", "a", "b"}, 6, 1, 3)
	p.Inclusive = true
	check(p, []string{"c", "a", "b", "z"}, 6, 2, 4)
	p.AnchorTime = base.Add(200000000).Format(time.RFC3339Nano)
	check(p, []string{"e", "d"}, 6, 0, 0)
	for _, p := range []PageParams{{Scope: "other"}, {Limit: -1}, {Limit: 41}, {Offset: -1}, {AnchorID: "a"}, {AnchorTime: "bad", AnchorID: "a"}, {Inclusive: true}} {
		if _, err := s.Page(ctx, p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
}

func TestArchiveCursors(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	s := New(db.DB)
	for _, id := range []string{"a", "b", "c"} {
		m := Metadata{ID: id, NativeTitle: "Разбор", UpdatedAt: time.Now().UTC()}
		if err := db.Update(ctx, func(tx *sql.Tx) error {
			if err := Save(ctx, tx, m); err != nil {
				return err
			}
			return SetArchived(ctx, tx, id, true)
		}); err != nil {
			t.Fatal(err)
		}
	}
	p := PageParams{Scope: "archived", Limit: 1, Query: "ЗБО"}
	first, err := s.Page(ctx, p)
	if err != nil || first.Total != 3 || len(first.Items) != 1 || first.Items[0].ID != "c" {
		t.Fatal(first, err)
	}
	p.AnchorID, p.AnchorTime, p.Inclusive = "c", first.Items[0].ArchivedAt, true
	page, err := s.Page(ctx, p)
	if err != nil || page.Rank != 1 || len(page.Items) != 2 || page.Items[1].ID != "b" {
		t.Fatal(page, err)
	}
	rows, err := s.Query(ctx, Query{Scope: "archived", Before: "b", Query: "разбор", Page: true})
	if err != nil || len(rows) != 1 || rows[0].ID != "a" {
		t.Fatal(rows, err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, rows[0]) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return SetArchived(ctx, tx, "a", false) }); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, "a"); err != nil || got.ArchivedAt != "" {
		t.Fatal(got, err)
	}
}
