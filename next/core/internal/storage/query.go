package storage

import (
	"context"
	"database/sql"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
)

type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Scan preserves sql.ErrNoRows for lookups on both a connection and a transaction.
func Scan(ctx context.Context, db Reader, query *goqu.SelectDataset, dest ...any) error {
	stmt, args, err := query.WithDialect("sqlite3").Prepared(true).ToSQL()
	if err != nil {
		return err
	}
	return db.QueryRowContext(ctx, stmt, args...).Scan(dest...)
}
