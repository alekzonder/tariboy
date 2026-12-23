package storage

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/doug-martin/goqu/v9"
)

func TestScanTransactionVisibility(t *testing.T) {
	t.Parallel()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	const name = "O'Brien"
	query := goqu.From("agents").Select("name").Where(goqu.Ex{"name": name})
	var got string
	abort := errors.New("abort")
	err = s.Update(ctx, func(tx *sql.Tx) error {
		if _, err := goqu.NewTx("sqlite3", tx).Insert("agents").Prepared(true).Rows(goqu.Record{"name": name}).Executor().ExecContext(ctx); err != nil {
			return err
		}
		if err := Scan(ctx, tx, query, &got); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) || got != name {
		t.Fatalf("uncommitted lookup = %q, %v", got, err)
	}
	if err := Scan(ctx, s.DB, query, &got); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("lookup after rollback = %v", err)
	}
	if err := Scan(ctx, s.DB, query.SetError(abort), &got); !errors.Is(err, abort) {
		t.Fatalf("query error = %v", err)
	}
}
