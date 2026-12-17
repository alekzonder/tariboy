package iteration

import (
	"database/sql"
	"encoding/json"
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
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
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
}
