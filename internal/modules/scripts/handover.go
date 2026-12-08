package scripts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// legacyTables are the daemon tables this module takes over, in import order:
// script_runs references scripts, so scripts comes first.
var legacyTables = []string{"scripts", "script_runs", "script_result_outbox"}

const handoverMetaPrefix = "handover:"

// ImportLegacy takes over the rows of the daemon's script tables once. It is
// safe to call on every start: a table with a local mark only confirms the
// handover to the core again. The core hands a table over in pages; per table
// the rows of every page and the mark are written in one transaction, so an
// error leaves nothing partly imported, and memory holds one page at a time.
// A failure between that commit and the confirmation is healed by the next
// call. When the core refuses a later page with handover_restarted (the
// database was compacted, or the daemon restarted, during the pass), the
// pass is rolled back and the table is read again from the first page, at
// most handoverPasses times.
//
// The core answers with JSON decoded by modkit.Client into float64 numbers, so
// an integer above 2^53 is rejected rather than rounded; the script tables
// hold only small integers (text ids, pids, exit codes, counters).
func (s *Store) ImportLegacy(ctx context.Context, core modkit.Core, opts ImportOptions) error {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	for _, table := range legacyTables {
		if err := s.importTable(ctx, core, table, log); err != nil {
			return fmt.Errorf("import %s: %w", table, err)
		}
	}
	return nil
}

// ImportOptions are the optional settings of ImportLegacy.
type ImportOptions struct {
	// Log receives the import warnings; nil means slog.Default().
	Log *slog.Logger
}

func (s *Store) importTable(ctx context.Context, core modkit.Core, table string, log *slog.Logger) error {
	_, marked, err := s.Meta(handoverMetaPrefix + table)
	if err != nil {
		return err
	}
	if marked {
		return core.HandoverDone(ctx, table)
	}
	handedOver := false
	for pass := 1; ; pass++ {
		handedOver, err = s.importPass(ctx, core, table, log)
		if !modkit.IsHandoverRestarted(err) || pass == handoverPasses {
			break
		}
		// The core's rowid cursor may point at another row now (the database
		// was compacted, or the daemon restarted, between two pages). The
		// failed pass rolled back what it wrote; read the table again.
		log.Warn("legacy script table changed its row order while it was read; reading it again from the first page",
			"table", table, "pass", pass)
	}
	if err != nil || handedOver {
		return err
	}
	return core.HandoverDone(ctx, table)
}

// handoverPasses is the most passes over one table in one import: a table
// whose later pages the core keeps refusing with handover_restarted fails the
// import like any other handover error.
const handoverPasses = 3

// importPass reads the table from the first page and writes it with the
// handover mark in one transaction. It reports handedOver when the core had
// handed the table over before, so there was nothing to read and nothing to
// confirm.
func (s *Store) importPass(ctx context.Context, core modkit.Core, table string, log *slog.Logger) (handedOver bool, err error) {
	resp, err := core.Handover(ctx, table, 0, modproto.HandoverDefaultLimit)
	if err != nil {
		return false, err
	}
	if resp.Done && len(resp.Rows) == 0 {
		// Nothing to import: a fresh installation, or the core handed the table
		// over before and this module database is new. In the second case the
		// rows can no longer be imported; the warning names the table once,
		// since the mark below keeps a restart from asking again.
		log.Warn("legacy script table was already handed over; no rows to import", "table", table)
		return true, s.SetMeta(handoverMetaPrefix+table, modkit.FormatTime(s.clock()))
	}
	return false, s.insertLegacyPages(ctx, core, table, resp, log)
}

// insertLegacyPages writes the rows of page and of every page after it, read
// from the core one at a time, and the handover mark in one transaction. A
// script_runs row whose script is not in the scripts table cannot satisfy the
// foreign key; it is skipped with a warning naming the run and the script.
func (s *Store) insertLegacyPages(ctx context.Context, core modkit.Core, table string, page modproto.HandoverResponse, log *slog.Logger) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols, err := tableColumns(tx, table)
	if err != nil {
		return err
	}
	stmts := &stmtCache{tx: tx, stmts: map[string]*sql.Stmt{}}
	defer stmts.close()
	n := 0
	for {
		for _, row := range page.Rows {
			if orphan, err := orphanRun(stmts, table, row); err != nil {
				return fmt.Errorf("row %d: %w", n, err)
			} else if orphan {
				log.Warn("legacy script run skipped: its script is missing", "run", row["id"], "script", row["script_id"])
				n++
				continue
			}
			if err := insertRow(stmts, table, cols, row, true); err != nil {
				return fmt.Errorf("row %d: %w", n, err)
			}
			n++
		}
		if !page.More {
			break
		}
		if page, err = core.Handover(ctx, table, page.Next, modproto.HandoverDefaultLimit); err != nil {
			return err
		}
		if page.Done {
			return fmt.Errorf("the core marked table %s handed over while it was read", table)
		}
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO meta(key,value) VALUES(?,?)`, handoverMetaPrefix+table, modkit.FormatTime(s.clock())); err != nil {
		return err
	}
	return tx.Commit()
}

// orphanRun reports whether row is a script_runs row whose script_id names no
// row of the scripts table.
func orphanRun(c *stmtCache, table string, row map[string]any) (bool, error) {
	if table != "script_runs" {
		return false, nil
	}
	stmt, err := c.prepare(`SELECT COUNT(*) FROM scripts WHERE id = ?`)
	if err != nil {
		return false, err
	}
	var found int
	err = stmt.QueryRow(row["script_id"]).Scan(&found)
	return found == 0, err
}

// timeColumns are the time columns of the three tables (every column of
// theirs ending in _at; TestTimeColumnsCoverTheSchema keeps it complete).
// insertRow stores their values in the canonical layout.
var timeColumns = map[string][]string{
	"scripts":              {"created_at", "next_run_at"},
	"script_runs":          {"created_at", "started_at", "finished_at"},
	"script_result_outbox": {"next_attempt_at", "published_at"},
}

type column struct {
	name    string
	integer bool
	notNull bool
	hasDef  bool
	pk      bool
}

func tableColumns(tx *sql.Tx, table string) ([]column, error) {
	rows, err := tx.Query(`SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []column
	for rows.Next() {
		var name, typ string
		var notNull, pk int
		var def sql.NullString
		if err := rows.Scan(&name, &typ, &notNull, &def, &pk); err != nil {
			return nil, err
		}
		cols = append(cols, column{name: name, integer: strings.EqualFold(typ, "INTEGER"), notNull: notNull != 0, hasDef: def.Valid, pk: pk == 1})
	}
	return cols, rows.Err()
}

// insertRow inserts one row by the module's columns. A key of the row the
// module does not have is ignored. A module column missing from the row, or
// NULL in the row for a NOT NULL column with a default, takes the default.
// With skipExisting a row whose primary key is there already is skipped;
// otherwise it fails as a unique violation.
func insertRow(tx execer, table string, cols []column, row map[string]any, skipExisting bool) error {
	var names, marks []string
	var args []any
	var key string
	for _, c := range cols {
		v, ok := row[c.name]
		if !ok || (v == nil && c.notNull && c.hasDef) {
			continue
		}
		arg, err := convertValue(c, v)
		if err != nil {
			return fmt.Errorf("column %s: %w", c.name, err)
		}
		if s, ok := arg.(string); ok && slices.Contains(timeColumns[table], c.name) {
			// Rows of an archive or a daemon before the canonical layout may
			// carry offsets or short fractions; a value that is not a time is
			// kept, as the daemon's backup restore kept it.
			arg, _ = normalizeTimeValue(s)
		}
		if c.pk {
			key = c.name
		}
		names = append(names, c.name)
		marks = append(marks, "?")
		args = append(args, arg)
	}
	if len(names) == 0 {
		return errors.New("no known columns")
	}
	if key == "" {
		return errors.New("row has no primary key")
	}
	query := `INSERT INTO ` + table + `(` + strings.Join(names, ",") + `) VALUES(` + strings.Join(marks, ",") + `)`
	if skipExisting {
		// ON CONFLICT on the primary key skips a row that is already there;
		// unlike INSERT OR IGNORE it does not swallow a CHECK or NOT NULL
		// violation.
		query += ` ON CONFLICT(` + key + `) DO NOTHING`
	}
	_, err := tx.Exec(query, args...)
	return err
}

// execer runs a statement: a *sql.Tx, or a stmtCache over one.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// stmtCache runs statements in tx, preparing each distinct query once: rows of
// a large table share a handful of column sets.
type stmtCache struct {
	tx    *sql.Tx
	stmts map[string]*sql.Stmt
}

func (c *stmtCache) Exec(query string, args ...any) (sql.Result, error) {
	stmt, err := c.prepare(query)
	if err != nil {
		return nil, err
	}
	return stmt.Exec(args...)
}

// prepare returns the statement of query, prepared in tx on first use.
func (c *stmtCache) prepare(query string) (*sql.Stmt, error) {
	stmt, ok := c.stmts[query]
	if !ok {
		var err error
		if stmt, err = c.tx.Prepare(query); err != nil {
			return nil, err
		}
		c.stmts[query] = stmt
	}
	return stmt, nil
}

func (c *stmtCache) close() {
	for _, stmt := range c.stmts {
		_ = stmt.Close()
	}
}

// convertValue converts a JSON-decoded value to the declared type of c.
func convertValue(c column, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	if c.integer {
		return toInt(v)
	}
	switch x := v.(type) {
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(x), nil
	}
	return nil, fmt.Errorf("unsupported value %T for a text column", v)
}

func toInt(v any) (int64, error) {
	switch x := v.(type) {
	case float64:
		if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
			return 0, fmt.Errorf("number %v is not an exact integer", x)
		}
		return int64(x), nil
	case json.Number:
		return strconv.ParseInt(x.String(), 10, 64)
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case string:
		return strconv.ParseInt(x, 10, 64)
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("unsupported value %T for an integer column", v)
}
