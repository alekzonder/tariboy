package sqlite

import (
	"database/sql"
	"testing"

	"github.com/doug-martin/goqu/v9"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

func TestAgentInstanceRetry(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	p, err := goose.NewProvider(goose.DialectSQLite3, db, nil,
		goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(AgentInstance()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := p.Up(ctx); err == nil {
		t.Fatal("migration succeeded without agents table")
	}
	if _, err := db.Exec("CREATE TABLE agents(name TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	q := goqu.New("sqlite3", db)
	if _, err := q.Insert("agents").Prepared(true).Rows(goqu.Record{"name": "bob"}).Executor().ExecContext(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var id sql.NullString
	if found, err := q.From("agents").Prepared(true).Select("instance").Where(goqu.Ex{"name": "bob"}).ScanValContext(ctx, &id); err != nil || !found || id.Valid {
		t.Fatalf("expected preserved row with unassigned instance, got %+v, %v", id, err)
	}
}
