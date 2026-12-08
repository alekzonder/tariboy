package store

import (
	"testing"
	"time"
)

func TestHandoverRowsDumpsEveryRowInRowidOrder(t *testing.T) {
	t.Parallel()
	s := open(t)
	rows, err := HandoverRows(s.DB, "script_result_outbox")
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty table: rows = %v, err = %v", rows, err)
	}
	// Keys sort the other way round than the insert order: rowid order wins.
	for i, key := range []string{"z", "a", "m"} {
		if _, err := s.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, attempts, next_attempt_at)
			VALUES (?, 's', ?, 'alice', ?, ?, '2026-12-08T00:00:00Z')`, key, "r"+key, []byte("body-"+key), i); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = HandoverRows(s.DB, "script_result_outbox")
	if err != nil {
		t.Fatal(err)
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
	for _, table := range []string{"secrets", "agents; DROP TABLE agents", "module_handover", ""} {
		if _, err := HandoverRows(s.DB, table); err == nil {
			t.Errorf("HandoverRows(%q) succeeded", table)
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
