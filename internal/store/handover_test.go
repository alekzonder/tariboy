package store

import (
	"database/sql"
	"fmt"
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
