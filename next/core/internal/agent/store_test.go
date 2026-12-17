package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func TestState(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a := Agent{Config: Config{Name: "bob", Image: "demo", Harness: "stub"}, Digest: "ab"}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err == nil {
		t.Fatal("duplicate")
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Queue(ctx, tx, "bob", 5) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error {
		ids, err := Pending(ctx, tx, "bob")
		if err != nil || len(ids) != 1 || ids[0] != 5 {
			t.Fatal(ids, err)
		}
		if err := Consume(ctx, tx, "bob", 5); err != nil {
			return err
		}
		return Remove(ctx, tx, "bob")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "bob"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err == nil {
		t.Fatal("reused mailbox")
	}
}

func TestRunningConfigReservesRoomToStop(t *testing.T) {
	t.Parallel()
	a := Agent{Running: true}
	a.Prompt = "x"
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	a.Prompt = strings.Repeat("x", storage.PageBytes-len(data)-1)
	if _, err := encode(a); err == nil {
		t.Fatal("configuration cannot fit when running changes to false")
	}
}
