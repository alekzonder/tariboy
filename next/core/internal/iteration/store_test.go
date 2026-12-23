package iteration

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestHistoryPages(t *testing.T) {
	t.Parallel()
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db.DB)
	ctx := t.Context()
	const count = 240
	err = db.Update(ctx, func(tx *sql.Tx) error {
		for i := range count {
			it := Iteration{ID: strconv.Itoa(i), Agent: "bob", Status: "done", Reason: strings.Repeat("x", 5000)}
			if err := Insert(ctx, tx, it); err != nil {
				return err
			}
			if err := Update(ctx, tx, &it); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	late := Iteration{ID: "0", Agent: "bob", Status: "failed"}
	err = db.Update(ctx, func(tx *sql.Tx) error { return Update(ctx, tx, &late) })
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("accepted repeat completion", err)
	}
	if got, err := s.Get(ctx, "0"); err != nil || got.Status != "done" {
		t.Fatal(got.Status, err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error {
		return Insert(ctx, tx, Iteration{ID: "foreign", Agent: "alice", Status: "running"})
	}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListPage(ctx, "bob", "foreign"); err != nil || len(rows) != 0 {
		t.Fatal(len(rows), err)
	}
	all, err := s.List(ctx, "bob")
	if err != nil || len(all) != count {
		t.Fatal(len(all), err)
	}
	after := ""
	remaining := count
	for {
		page, err := s.ListPage(ctx, "bob", after)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		raw, err := json.Marshal(page)
		if err != nil || len(raw) >= rpckit.MaxMessageSize || len(page) > 100 {
			t.Fatal(err, len(page), len(raw))
		}
		for _, it := range page {
			remaining--
			if it.ID != strconv.Itoa(remaining) {
				t.Fatal(it.ID, remaining)
			}
			after = it.ID
		}
	}
	if remaining != 0 {
		t.Fatal(remaining)
	}
	if got, err := s.Latest(ctx, "bob"); err != nil || got.ID != strconv.Itoa(count-1) {
		t.Fatalf("latest bob iteration = %q, %v", got.ID, err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return RemoveAgent(ctx, tx, "bob") }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Latest(ctx, "bob"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("removed agent still has history: %v", err)
	}
	if got, err := s.Latest(ctx, "alice"); err != nil || got.ID != "foreign" {
		t.Fatal("lost unrelated history", got, err)
	}
}
