package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strings"
	"testing"
	"time"
)

func TestHandoverRowsDumpsEveryRowInRowidOrder(t *testing.T) {
	t.Parallel()
	s := open(t)
	page, err := HandoverRows(s.DB, "script_result_outbox", 0, 10)
	if err != nil || len(page.Rows) != 0 || page.More || page.Next != 0 {
		t.Fatalf("empty table: page = %+v, err = %v", page, err)
	}
	// Keys sort the other way round than the insert order: rowid order wins.
	for i, key := range []string{"z", "a", "m"} {
		if _, err := s.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, attempts, next_attempt_at)
			VALUES (?, 's', ?, 'alice', ?, ?, '2026-12-08T00:00:00Z')`, key, "r"+key, []byte("body-"+key), i); err != nil {
			t.Fatal(err)
		}
	}
	page, err = HandoverRows(s.DB, "script_result_outbox", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	rows := page.Rows
	if _, ok := rows[0]["rowid"]; ok {
		t.Fatalf("row carries the rowid: %v", rows[0])
	}
	var keys []string
	for _, r := range rows {
		keys = append(keys, r["idempotency_key"].(string))
	}
	if len(keys) != 3 || keys[0] != "z" || keys[1] != "a" || keys[2] != "m" {
		t.Fatalf("keys = %v, want z a m", keys)
	}
	if got := rows[0]["payload"]; got != "body-z" {
		t.Fatalf("payload = %#v, want the string body-z", got)
	}
	if got := rows[2]["attempts"]; got != int64(2) {
		t.Fatalf("attempts = %#v, want int64 2", got)
	}
}

func TestHandoverRowsRejectsTableOutsideTheAllowlist(t *testing.T) {
	t.Parallel()
	s := open(t)
	for _, table := range []string{"secrets", "agents; DROP TABLE agents", "module_handover", "sqlite_sequence", ""} {
		if _, err := HandoverRows(s.DB, table, 0, 10); err == nil {
			t.Errorf("HandoverRows(%q) succeeded", table)
		}
		if _, err := HandoverSequence(s.DB, table); err == nil {
			t.Errorf("HandoverSequence(%q) succeeded", table)
		}
		if _, err := HandoverDone(s.DB, table); err == nil {
			t.Errorf("HandoverDone(%q) succeeded", table)
		}
		if err := MarkHandoverDone(s.DB, table, "scripts", time.Now()); err == nil {
			t.Errorf("MarkHandoverDone(%q) succeeded", table)
		}
	}
}

func TestHandoverDoneIsIdempotent(t *testing.T) {
	t.Parallel()
	s := open(t)
	done, err := HandoverDone(s.DB, "scripts")
	if err != nil || done {
		t.Fatalf("before = %v, %v", done, err)
	}
	first := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	if err := MarkHandoverDone(s.DB, "scripts", "scripts", first); err != nil {
		t.Fatal(err)
	}
	if err := MarkHandoverDone(s.DB, "scripts", "scripts", first.Add(time.Hour)); err != nil {
		t.Fatalf("second mark: %v", err)
	}
	done, err = HandoverDone(s.DB, "scripts")
	if err != nil || !done {
		t.Fatalf("after = %v, %v", done, err)
	}
	var n int
	var at string
	if err := s.DB.QueryRow(`SELECT COUNT(*), MIN(done_at) FROM module_handover WHERE table_name='scripts'`).Scan(&n, &at); err != nil {
		t.Fatal(err)
	}
	if n != 1 || at != FormatTime(first) {
		t.Fatalf("rows = %d done_at = %s, want one row with the first time", n, at)
	}
}

// Pages follow the rowid: each page ends at its last row's rowid, the next
// page starts after it, and More tells whether rows remain.
func TestHandoverRowsPagesByRowid(t *testing.T) {
	t.Parallel()
	s := open(t)
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		if _, err := s.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, attempts, next_attempt_at)
			VALUES (?, 's', ?, 'alice', 'p', 0, '2026-12-08T00:00:00Z')`, key, "r"+key); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	after := int64(0)
	for pages := 0; ; pages++ {
		if pages > 3 {
			t.Fatal("paging does not end")
		}
		page, err := HandoverRows(s.DB, "script_result_outbox", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Rows {
			keys = append(keys, r["idempotency_key"].(string))
		}
		if len(page.Rows) > 0 && page.Next <= after {
			t.Fatalf("next = %d after %d", page.Next, after)
		}
		after = page.Next
		if !page.More {
			break
		}
	}
	if strings.Join(keys, "") != "abcde" {
		t.Fatalf("keys = %v, want a..e once each", keys)
	}
}

// A large table pages through completely in bounded time, one bounded page
// at a time.
func TestHandoverRowsPagesALargeTable(t *testing.T) {
	if testing.Short() {
		t.Skip("inserts 100k rows")
	}
	t.Parallel()
	s := open(t)
	const total = 100_000
	insertScriptRuns(t, s, total)
	start := time.Now()
	n, pages, after := 0, 0, int64(0)
	for {
		page, err := HandoverRows(s.DB, "script_runs", after, 5000)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) > 5000 {
			t.Fatalf("page of %d rows, want at most the limit", len(page.Rows))
		}
		n += len(page.Rows)
		pages++
		after = page.Next
		if !page.More {
			break
		}
	}
	if n != total || pages != total/5000 {
		t.Fatalf("rows = %d in %d pages, want %d in %d", n, pages, total, total/5000)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("paging took %s", d)
	}
}

// insertScriptRuns inserts one script and n runs of it in one transaction.
func insertScriptRuns(t *testing.T, s *Store, n int) {
	t.Helper()
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO scripts(id, agent, name, description, command, mode, state, created_at)
		VALUES ('s', 'alice', 'n', 'd', 'true', 'once', 'completed', '2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO script_runs(id, script_id, agent, status, created_at)
		VALUES (?, 's', 'alice', 'succeeded', '2026-12-08T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	for i := range n {
		if _, err := stmt.Exec(fmt.Sprintf("r%06d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestHandoverSequence(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int64) {
		t.Helper()
		if got, err := HandoverSequence(db, "scripts"); err != nil || got != want {
			t.Fatalf("sequence = %d, %v, want %d", got, err, want)
		}
	}
	if _, err := HandoverSequence(db, "scripts"); err == nil {
		t.Fatal("missing sqlite_sequence table accepted")
	}
	exec(`CREATE TABLE scripts(id INTEGER PRIMARY KEY AUTOINCREMENT)`)
	check(0)
	exec(`INSERT INTO scripts VALUES (7), (8), (9007199254740993)`)
	exec(`DELETE FROM scripts WHERE id > 8`)
	check(9007199254740993)
	exec(`DELETE FROM scripts`)
	check(9007199254740993)

	for _, query := range []string{
		`UPDATE sqlite_sequence SET seq = NULL`,
		`UPDATE sqlite_sequence SET seq = -1`,
		`UPDATE sqlite_sequence SET seq = '123'`,
		`UPDATE sqlite_sequence SET seq = 1.5`,
		`UPDATE sqlite_sequence SET seq = 7; INSERT INTO sqlite_sequence VALUES ('scripts', 8)`,
	} {
		exec(query)
		if got, err := HandoverSequence(db, "scripts"); err == nil {
			t.Errorf("after %s: accepted sequence %d", query, got)
		}
	}
}

// Use only in sequential tests. The synthetic grant changes the shared host allowlist.
func strictHandoverTable(t *testing.T) string {
	t.Helper()
	const table = "handover_values"
	if _, exists := LegacyModuleTables["fixture"]; exists {
		t.Fatal("fixture module already registered")
	}
	LegacyModuleTables["fixture"] = []string{table}
	t.Cleanup(func() { delete(LegacyModuleTables, "fixture") })
	return table
}

// Sequential because strictHandoverTable changes the host list.
func TestHandoverRowsStrict(t *testing.T) {
	table := strictHandoverTable(t)
	s := open(t)
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := s.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, `CREATE TABLE handover_values (id INTEGER PRIMARY KEY, label TEXT, n INTEGER, amount REAL, note TEXT)`)
	read := func(t *testing.T, after int64) HandoverPage {
		t.Helper()
		page, err := HandoverRows(s.DB, table, after, 10)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := read(t, 0); page.Rows == nil || len(page.Rows) != 0 || page.Next != 0 || page.More {
		t.Fatal("expected an empty first page")
	}
	const label = "abc\x00\uFFFD\U0001F98A"
	exec(t, `INSERT INTO handover_values VALUES (7, ?, -9223372036854775808, 0.125, NULL)`, label)
	if page := read(t, 0); len(page.Rows) != 1 || page.Next != 7 || page.More ||
		!maps.Equal(page.Rows[0], map[string]any{
			"id": int64(7), "label": label, "n": int64(math.MinInt64), "amount": 0.125, "note": nil,
		}) {
		t.Fatalf("unexpected values in %+v", page)
	}

	const secret = "synthetic-handover-secret"
	for _, tc := range []struct {
		name             string
		id               int64
		label, n, amount any
	}{
		{"negative id", -1, secret, 1, 2},
		{"zero id", 0, secret, 1, 2},
		{"invalid text", 8, secret + "\x00\xff", 1, 2},
		{"blob in text", 8, []byte(secret), 1, 2},
		{"empty blob", 8, []byte{}, 1, 2},
		{"text in integer", 8, "", secret, 2},
		{"real in integer", 8, "", 1.5, 2},
		{"text in real", 8, "", 1, secret},
		{"infinite real", 8, "", 1, math.Inf(1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(t, `INSERT INTO handover_values VALUES (?, ?, ?, ?, ?)`, tc.id, tc.label, tc.n, tc.amount, secret)
			page, err := HandoverRows(s.DB, table, 0, 10)
			if err == nil || len(page.Rows) != 0 || page.Next != 0 || page.More {
				t.Errorf("lossy page accepted or partially returned (%d rows)", len(page.Rows))
			} else if strings.Contains(err.Error(), secret) {
				t.Error("error contains source data")
			}
			exec(t, `UPDATE handover_values SET id = 9, label = '', n = 9007199254740993, amount = 2 WHERE id = ?`, tc.id)
			if replay := read(t, 0); len(replay.Rows) != 2 || replay.Next != 9 || replay.More ||
				replay.Rows[1]["n"] != int64(9007199254740993) || replay.Rows[1]["amount"] != float64(2) {
				t.Error("replay did not preserve repaired rows")
			}
			exec(t, `DELETE FROM handover_values WHERE id = 9`)
		})
	}
	if end := read(t, 7); len(end.Rows) != 0 || end.Next != 7 || end.More {
		t.Fatal("empty continuation must preserve cursor")
	}
	exec(t, `ALTER TABLE handover_values ADD COLUMN other NUMERIC DEFAULT 1`)
	if _, err := HandoverRows(s.DB, table, 0, 10); err == nil {
		t.Error("unexpected column type accepted")
	}
}

func TestHandoverRowSize(t *testing.T) {
	t.Parallel()
	const chunk = handoverTextChunkBytes
	// Both a four-byte rune and an escaped line separator straddle chunk boundaries.
	row := map[string]any{
		"first":  strings.Repeat("x", chunk-1) + "\U0001F98A",
		"second": strings.Repeat("y", chunk-2) + "\u2028\u2029" + strings.Repeat("<>&\x00\n\"\\", chunk),
		"id":     int64(math.MaxInt64), "amount": 0.125, "note": nil,
	}
	for name, rec := range map[string]map[string]any{
		"small":                {"text": "a\x00<b"},
		"multiple large cells": row,
	} {
		t.Run(name, func(t *testing.T) {
			before := maps.Clone(rec)
			encoded, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			size := len(encoded)
			for _, budget := range []int{size + 1, size, size - 1, size / 2, 0} {
				got, err := handoverRowSize(rec, budget)
				if want := min(size, budget+1); err != nil || got != want {
					t.Errorf("budget %d: size %d, err %v, want %d", budget, got, err, want)
				}
				if !maps.Equal(rec, before) {
					t.Fatal("sizing changed the row")
				}
			}
		})
	}
}

// Sequential because strictHandoverTable changes the host list.
func TestHandoverRowsStrictPageBytes(t *testing.T) {
	table := strictHandoverTable(t)
	s := open(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(after int64, limit int, next int64, more bool, payloads ...string) {
		t.Helper()
		page, err := HandoverRows(s.DB, table, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		if page.Rows == nil || len(page.Rows) != len(payloads) || page.Next != next || page.More != more {
			t.Fatalf("after %d: got %d rows, next %d, more %t, want %d rows, next %d, more %t",
				after, len(page.Rows), page.Next, page.More, len(payloads), next, more)
		}
		for i, want := range payloads {
			if page.Rows[i]["payload"] != want {
				t.Fatalf("after %d: payload %d changed", after, i)
			}
		}
	}
	exec(`CREATE TABLE handover_values (id INTEGER PRIMARY KEY, payload TEXT)`)
	check(0, 10, 0, false)

	// The brackets and comma count. Adding one byte pushes row 17 onto the next page.
	const target = 4 << 20
	const prefix = "<\x00\u2028\U0001F98A"
	base, err := json.Marshal([]map[string]any{{"id": 2, "payload": prefix}, {"id": 17, "payload": ""}})
	if err != nil {
		t.Fatal(err)
	}
	fill := prefix + strings.Repeat("x", target-len(base))
	exec(`INSERT INTO handover_values VALUES (2, ?), (17, '')`, fill)
	check(0, 10, 17, false, fill, "")
	check(0, 1, 2, true, fill)
	exec(`UPDATE handover_values SET payload = 'y' WHERE id = 17`)
	check(0, 10, 2, true, fill)
	check(2, 10, 17, false, "y")

	// Each character expands to six bytes on the wire. Oversize rows travel alone.
	large := strings.Repeat("\x00<>&", 180_000)
	const last = 9007199254740993
	exec(`UPDATE handover_values SET payload = ? WHERE id = 2`, large)
	exec(`INSERT INTO handover_values VALUES (?, ?)`, last, large)
	check(0, 10, 2, true, large)
	check(2, 10, 17, true, "y")
	check(17, 10, last, false, large)
	check(last, 10, last, false)
}

func TestHandoverScriptsPageBytes(t *testing.T) {
	t.Parallel()
	s := open(t)
	large := strings.Repeat("<", 700_000)
	for _, key := range []string{"a", "b"} {
		if _, err := s.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, next_attempt_at)
			VALUES (?, 's', ?, 'alice', ?, '2026-12-08T00:00:00Z')`, key, "r"+key, []byte(large)); err != nil {
			t.Fatal(err)
		}
	}
	page, err := HandoverRows(s.DB, "script_result_outbox", 0, 2)
	if err != nil || len(page.Rows) != 2 || page.More || page.Rows[1]["payload"] != large {
		t.Fatalf("Scripts: got %d rows, more %t, err %v", len(page.Rows), page.More, err)
	}
}
