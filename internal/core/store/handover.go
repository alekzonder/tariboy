package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"
	"unicode/utf8"
)

// LegacyModuleTables lists, per module, the daemon tables the module may take
// over once. A module reads them through the handover routes and nothing else.
var LegacyModuleTables = map[string][]string{
	"scheduler": {"scheduler_handover"},
	"scripts":   {"scripts", "script_runs", "script_result_outbox"},
}

// StrictHandover applies to every new table. Only the original Scripts
// tables retain their historical cursor and blob-to-string conversion.
func StrictHandover(table string) bool {
	return table != "scripts" && table != "script_runs" && table != "script_result_outbox"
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
	// order. Only Scripts accepts blobs and returns them as strings.
	Rows []map[string]any
	// Next is the rowid of the last row of the page, the cursor of the next
	// page; with no rows it is the cursor the page was read after.
	Next int64
	// More tells that rows follow the page.
	More bool
}

// The strict page target covers the encoded JSON rows array. A larger row
// travels alone so the cursor can always advance.
const handoverPageBytes = 4 << 20
const handoverTextChunkBytes = 32 << 10

// HandoverRows returns at most limit rows of a legacy module table with a
// rowid greater than after, in rowid order. A limit below 1 reads one row.
// Strict pages also stop at handoverPageBytes. We still scan one lookahead
// row that may not fit and will be read again on the next page.
func HandoverRows(db *sql.DB, table string, after int64, limit int) (HandoverPage, error) {
	if err := handoverTable(table); err != nil {
		return HandoverPage{}, err
	}
	limit = max(limit, 1)
	strict := StrictHandover(table)
	query := `SELECT rowid, * FROM ` + table
	args := []any{limit + 1}
	// On the first strict page we must see nonpositive rowids to reject
	// them. Subsequent pages can seek directly to the next row.
	if !strict || after != 0 {
		query += ` WHERE rowid > ?`
		args = []any{after, limit + 1}
	}
	rows, err := db.Query(query+` ORDER BY rowid LIMIT ?`, args...)
	if err != nil {
		return HandoverPage{}, fmt.Errorf("read table %s: %w", table, err)
	}
	defer rows.Close()
	cols, err := rows.ColumnTypes()
	if err != nil {
		return HandoverPage{}, err
	}
	page := HandoverPage{Rows: []map[string]any{}, Next: after}
	remaining := handoverPageBytes - len("[]")
	for rows.Next() {
		if len(page.Rows) == limit || remaining <= 0 {
			page.More = true
			break
		}
		rowid, rec, err := scanHandoverRow(rows, cols, strict)
		if err != nil {
			return HandoverPage{}, err
		}
		if strict {
			if rowid <= page.Next {
				return HandoverPage{}, errors.New("invalid handover rowid")
			}
			if len(page.Rows) > 0 {
				remaining-- // comma
			}
			size, err := handoverRowSize(rec, remaining)
			if err != nil {
				return HandoverPage{}, errors.New("invalid handover value")
			}
			if size > remaining && len(page.Rows) > 0 {
				page.More = true
				break
			}
			remaining -= size
		}
		page.Rows = append(page.Rows, rec)
		page.Next = rowid
	}
	if err := rows.Err(); err != nil {
		return HandoverPage{}, err
	}
	return page, nil
}

// handoverRowSize returns the JSON size of a validated row, capped at budget+1.
// Encode large text in chunks so an escaped lookahead never needs a full copy.
func handoverRowSize(rec map[string]any, budget int) (int, error) {
	small := rec
	extra := 0
	for key, value := range rec {
		text, ok := value.(string)
		if !ok || len(text) < handoverTextChunkBytes {
			continue
		}
		if len(text) > budget-extra {
			return budget + 1, nil
		}
		if extra == 0 {
			small = maps.Clone(rec)
		}
		small[key] = "" // Count the surrounding quotes once in the row.
		for len(text) > 0 {
			n := min(len(text), handoverTextChunkBytes)
			for n < len(text) && !utf8.RuneStart(text[n]) {
				n--
			}
			encoded, err := json.Marshal(text[:n])
			if err != nil {
				return 0, err
			}
			extra += len(encoded) - 2
			if extra > budget {
				return budget + 1, nil
			}
			text = text[n:]
		}
	}
	encoded, err := json.Marshal(small)
	return min(len(encoded)+extra, budget+1), err
}

// scanHandoverRow scans a row of SELECT rowid, *: the rowid and the other
// columns as a map.
func scanHandoverRow(rows *sql.Rows, cols []*sql.ColumnType, strict bool) (int64, map[string]any, error) {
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
		if strict {
			if !validHandoverCell(cols[i].DatabaseTypeName(), cells[i]) {
				return 0, nil, errors.New("invalid handover value")
			}
		} else if b, ok := cells[i].([]byte); ok {
			cells[i] = string(b)
		}
		rec[cols[i].Name()] = cells[i]
	}
	return rowid, rec, nil
}

// Scanning into any preserves the SQLite storage class independently of
// the declared column type. JSON would silently replace invalid UTF-8.
func validHandoverCell(declared string, value any) bool {
	switch declared {
	case "INTEGER":
		_, ok := value.(int64)
		return value == nil || ok
	case "REAL":
		n, ok := value.(float64)
		return value == nil || ok && !math.IsInf(n, 0) && !math.IsNaN(n)
	case "TEXT":
		s, ok := value.(string)
		return value == nil || ok && utf8.ValidString(s)
	default:
		return false
	}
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
