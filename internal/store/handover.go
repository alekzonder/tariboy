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

// HandoverRows returns every row of a legacy module table as a map keyed by
// column name, in rowid order. Blob values are returned as strings.
func HandoverRows(db *sql.DB, table string) ([]map[string]any, error) {
	if err := handoverTable(table); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT * FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("read table %s: %w", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		cells := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cells {
			ptrs[i] = &cells[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		rec := make(map[string]any, len(cols))
		for i, c := range cols {
			if b, ok := cells[i].([]byte); ok {
				rec[c] = string(b)
			} else {
				rec[c] = cells[i]
			}
		}
		out = append(out, rec)
	}
	return out, rows.Err()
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
