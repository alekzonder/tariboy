package store

import (
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// LegacyModuleTables lists, per module, the daemon tables the module may take
// over once. A module reads them through the handover routes and nothing else.
var LegacyModuleTables = map[string][]string{
	"scripts": {"scripts", "script_runs", "script_result_outbox"},
}

// handoverTable validates table against LegacyModuleTables before it is put
// into SQL.
func handoverTable(table string) error {
	for _, tables := range LegacyModuleTables {
		if slices.Contains(tables, table) {
			return nil
		}
	}
	return fmt.Errorf("table %q is not a legacy module table", table)
}

// HandoverSequence returns the AUTOINCREMENT counter, or zero if SQLite
// has no entry for the table.
func HandoverSequence(db *sql.DB, table string) (int64, error) {
	if err := handoverTable(table); err != nil {
		return 0, err
	}
	var count int
	var value any
	err := db.QueryRow(`SELECT COUNT(*), MAX(seq) FROM sqlite_sequence WHERE name = ?`, table).Scan(&count, &value)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	// sqlite_sequence has neither a unique name constraint nor a declared seq type.
	seq, ok := value.(int64)
	if count != 1 || !ok || seq < 0 {
		return 0, fmt.Errorf("invalid SQLite sequence for table %s", table)
	}
	return seq, nil
}

// HandoverPage is one page of a legacy module table.
type HandoverPage struct {
	// Rows are the rows of the page as maps keyed by column name, in rowid
	// order. Blob values are strings.
	Rows []map[string]any
	// Next is the rowid of the last row of the page, the cursor of the next
	// page; with no rows it is the cursor the page was read after.
	Next int64
	// More tells that rows follow the page.
	More bool
}

// HandoverRows returns at most limit rows of a legacy module table with a
// rowid greater than after, in rowid order. A limit below 1 reads one row.
func HandoverRows(db *sql.DB, table string, after int64, limit int) (HandoverPage, error) {
	if err := handoverTable(table); err != nil {
		return HandoverPage{}, err
	}
	limit = max(limit, 1)
	rows, err := db.Query(`SELECT rowid, * FROM `+table+` WHERE rowid > ? ORDER BY rowid LIMIT ?`, after, limit+1)
	if err != nil {
		return HandoverPage{}, fmt.Errorf("read table %s: %w", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return HandoverPage{}, err
	}
	page := HandoverPage{Rows: []map[string]any{}, Next: after}
	for rows.Next() {
		if len(page.Rows) == limit {
			page.More = true
			break
		}
		rowid, rec, err := scanHandoverRow(rows, cols)
		if err != nil {
			return HandoverPage{}, err
		}
		page.Rows = append(page.Rows, rec)
		page.Next = rowid
	}
	return page, rows.Err()
}

// scanHandoverRow scans a row of SELECT rowid, *: the rowid and the other
// columns as a map.
func scanHandoverRow(rows *sql.Rows, cols []string) (int64, map[string]any, error) {
	cells := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	var rowid int64
	ptrs[0] = &rowid
	for i := 1; i < len(cols); i++ {
		ptrs[i] = &cells[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return 0, nil, err
	}
	rec := make(map[string]any, len(cols)-1)
	for i := 1; i < len(cols); i++ {
		if b, ok := cells[i].([]byte); ok {
			rec[cols[i]] = string(b)
		} else {
			rec[cols[i]] = cells[i]
		}
	}
	return rowid, rec, nil
}

// HandoverDone reports whether the table was handed over.
func HandoverDone(db *sql.DB, table string) (bool, error) {
	if err := handoverTable(table); err != nil {
		return false, err
	}
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM module_handover WHERE table_name = ?`, table).Scan(&n)
	return n > 0, err
}

// MarkHandoverDone records that module took the table over. A second call
// keeps the first record.
func MarkHandoverDone(db *sql.DB, table, module string, at time.Time) error {
	if err := handoverTable(table); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO module_handover(table_name, module, done_at) VALUES (?, ?, ?)
		ON CONFLICT(table_name) DO NOTHING`, table, module, FormatTime(at))
	return err
}
