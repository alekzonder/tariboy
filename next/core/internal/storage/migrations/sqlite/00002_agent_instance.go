package sqlite

import (
	"context"
	"database/sql"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"github.com/pressly/goose/v3"
)

func AgentInstance() *goose.Migration {
	return goose.NewGoMigration(2, &goose.GoFunc{RunTx: addAgentInstance}, nil)
}

// SQLite has no ADD COLUMN IF NOT EXISTS. Both layouts shipped before goose.
func addAgentInstance(ctx context.Context, tx *sql.Tx) error {
	q := goqu.NewTx("sqlite3", tx)
	var column string
	found, err := q.From(goqu.L("pragma_table_info('agents')")).Prepared(true).
		Select("name").Where(goqu.Ex{"name": "instance"}).ScanValContext(ctx, &column)
	if err != nil || found {
		return err
	}
	_, err = tx.ExecContext(ctx, "ALTER TABLE agents ADD COLUMN instance TEXT")
	return err
}
