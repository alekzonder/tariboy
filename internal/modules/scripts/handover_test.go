package scripts

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

var importNow = time.Date(2026, 8, 20, 7, 0, 0, 0, time.UTC)

func newImportStore(t *testing.T) *Store {
	t.Helper()
	return newContractStore(t, importNow)
}

// legacyFixture sets one script, two runs and two outbox rows on the fake core,
// shaped like the daemon's rows: quiet_exit is a column the module lacks,
// NULLs are nil, numbers are float64 after the JSON round trip.
func legacyFixture(t *testing.T, core *fakeCore) {
	t.Helper()
	core.setRows(t, "scripts", []map[string]any{{
		"id": "scr-alice-20260801000000-000000001", "agent": "alice", "name": "watch", "description": "d",
		"command": "poll", "mode": "every", "interval_seconds": 30, "quiet_exit": nil,
		"state": "completed", "created_at": "2026-08-01T00:00:00.000000000Z", "next_run_at": nil,
	}})
	core.setRows(t, "script_runs", []map[string]any{
		{"id": "srun-alice-20260801000000-000000001", "script_id": "scr-alice-20260801000000-000000001", "agent": "alice",
			"status": "failed", "cancel_requested": 0, "pid": nil, "exit_code": 2,
			"created_at": "2026-08-01T00:00:00.000000000Z", "started_at": "2026-08-01T00:00:01.000000000Z",
			"finished_at": "2026-08-01T00:00:02.000000000Z", "log_path": "/a/scripts/1.log"},
		{"id": "srun-alice-20260801000100-000000001", "script_id": "scr-alice-20260801000000-000000001", "agent": "alice",
			"status": "pending", "cancel_requested": 0, "pid": nil, "exit_code": nil,
			"created_at": "2026-08-01T00:01:00.000000000Z", "started_at": nil, "finished_at": nil, "log_path": ""},
	})
	core.setRows(t, "script_result_outbox", []map[string]any{
		{"idempotency_key": "script-result:srun-alice-20260801000000-000000001", "script_id": "scr-alice-20260801000000-000000001",
			"run_id": "srun-alice-20260801000000-000000001", "agent": "alice", "payload": `{"status":"failed"}`,
			"attempts": 3, "next_attempt_at": "2026-08-01T00:00:02.000000000Z", "published_at": "", "message_id": "", "last_error": "boom"},
		// A row from an older daemon without the optional columns: defaults apply.
		{"idempotency_key": "script-result:x", "script_id": "scr-alice-20260801000000-000000001",
			"run_id": "srun-x", "agent": "alice", "payload": "{}", "next_attempt_at": "2026-08-01T00:00:03.000000000Z"},
	})
}

func countRows(t *testing.T, st *Store, table string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImportLegacyKeepsIdsStatusesAndUnpublishedOutbox(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	legacyFixture(t, core)
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	def, err := st.GetDefinition("alice", "scr-alice-20260801000000-000000001")
	if err != nil || def.State != StateCompleted || def.IntervalSeconds != 30 || def.Mode != ModeEvery || def.NextRunAt != "" {
		t.Fatalf("definition = %#v err=%v", def, err)
	}
	if def.LatestRun == nil || def.LatestRun.Status != RunPending {
		t.Fatalf("latest run = %#v", def.LatestRun)
	}
	failed, err := st.GetRun("alice", "srun-alice-20260801000000-000000001")
	if err != nil || failed.Status != RunFailed || failed.ExitCode == nil || *failed.ExitCode != 2 || failed.PID != nil || failed.LogPath != "/a/scripts/1.log" {
		t.Fatalf("failed run = %#v err=%v", failed, err)
	}
	var unpublished, attempts int
	var lastError, messageID string
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM script_result_outbox WHERE published_at=''`).Scan(&unpublished); err != nil || unpublished != 2 {
		t.Fatalf("unpublished = %d err=%v", unpublished, err)
	}
	if err := st.db.QueryRow(`SELECT attempts,last_error FROM script_result_outbox WHERE run_id='srun-alice-20260801000000-000000001'`).Scan(&attempts, &lastError); err != nil || attempts != 3 || lastError != "boom" {
		t.Fatalf("attempts=%d last_error=%q err=%v", attempts, lastError, err)
	}
	if err := st.db.QueryRow(`SELECT attempts,message_id FROM script_result_outbox WHERE run_id='srun-x'`).Scan(&attempts, &messageID); err != nil || attempts != 0 || messageID != "" {
		t.Fatalf("defaults: attempts=%d message_id=%q err=%v", attempts, messageID, err)
	}
	want := []string{
		"Handover scripts", "HandoverDone scripts",
		"Handover script_runs", "HandoverDone script_runs",
		"Handover script_result_outbox", "HandoverDone script_result_outbox",
	}
	if got := core.callLog(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	// An imported pending run is claimable like a new one.
	if claimed, err := st.ClaimRun("alice", def.LatestRun.ID, "2026-08-20T07:00:00Z", "/a/scripts/2.log"); err != nil || !claimed {
		t.Fatalf("claim of an imported pending run: %v %v", claimed, err)
	}
}

func TestImportLegacySecondRunDoesNothingButConfirm(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	legacyFixture(t, core)
	ctx := context.Background()
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	before := core.callLog()
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	got := core.callLog()[len(before):]
	want := []string{"HandoverDone scripts", "HandoverDone script_runs", "HandoverDone script_result_outbox"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("second run calls = %v, want %v", got, want)
	}
	if n := countRows(t, st, "scripts") + countRows(t, st, "script_runs"); n != 3 {
		t.Fatalf("rows after second run = %d", n)
	}
}

// A failure between the local commit and done is healed by the next run: the
// rows are imported once and done is called.
func TestImportLegacyHealsAFailureBeforeDone(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	legacyFixture(t, core)
	boom := errors.New("core went away")
	core.doneErr["script_runs"] = boom
	ctx := context.Background()
	err := st.ImportLegacy(ctx, core, ImportOptions{})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if core.isDone("script_runs") || core.isDone("script_result_outbox") || !core.isDone("scripts") {
		t.Fatalf("done flags after failure: runs=%v outbox=%v scripts=%v", core.isDone("script_runs"), core.isDone("script_result_outbox"), core.isDone("scripts"))
	}
	if countRows(t, st, "script_runs") != 2 || countRows(t, st, "script_result_outbox") != 0 {
		t.Fatal("the committed table is not kept, or a later table was imported")
	}
	before := len(core.callLog())
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"HandoverDone scripts", "HandoverDone script_runs",
		"Handover script_result_outbox", "HandoverDone script_result_outbox",
	}
	if got := core.callLog()[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("second run calls = %v, want %v", got, want)
	}
	for _, table := range legacyTables {
		if !core.isDone(table) {
			t.Fatalf("%s not done", table)
		}
	}
	if countRows(t, st, "scripts") != 1 || countRows(t, st, "script_runs") != 2 || countRows(t, st, "script_result_outbox") != 2 {
		t.Fatal("rows duplicated or lost after the retry")
	}
}

func TestImportLegacyDoneWithoutRowsIsANoOp(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	for _, table := range legacyTables {
		core.setDone(table)
	}
	ctx := context.Background()
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, table := range legacyTables {
		if countRows(t, st, table) != 0 {
			t.Fatalf("%s has rows", table)
		}
		if _, ok, err := st.Meta("handover:" + table); err != nil || !ok {
			t.Fatalf("mark for %s: ok=%v err=%v", table, ok, err)
		}
	}
	for _, call := range core.callLog() {
		if call[:12] == "HandoverDone" {
			t.Fatalf("done called for an already handed over table: %v", core.callLog())
		}
	}
	// A restart confirms the marks and asks for nothing.
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestImportLegacyFreshInstallationWritesMarksAndConfirms(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore() // no rows, not done
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, table := range legacyTables {
		if !core.isDone(table) {
			t.Fatalf("%s not confirmed", table)
		}
		if _, ok, _ := st.Meta("handover:" + table); !ok {
			t.Fatalf("no mark for %s", table)
		}
	}
}

func TestImportLegacyHandoverErrorImportsNothing(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	legacyFixture(t, core)
	boom := errors.New("unreachable")
	core.handoverErr["script_runs"] = boom
	ctx := context.Background()
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if countRows(t, st, "script_runs") != 0 {
		t.Fatal("rows of the failed table were imported")
	}
	if _, ok, _ := st.Meta("handover:script_runs"); ok {
		t.Fatal("mark written for the failed table")
	}
	if err := st.ImportLegacy(ctx, core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if countRows(t, st, "script_runs") != 2 {
		t.Fatal("retry did not import")
	}
}

// One bad row rolls back the whole table: no rows, no mark, no done.
func TestImportLegacyBadRowIsAtomic(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	legacyFixture(t, core)
	core.setRows(t, "script_runs", []map[string]any{
		{"id": "srun-ok", "script_id": "scr-alice-20260801000000-000000001", "agent": "alice", "status": "succeeded", "created_at": "t"},
		{"id": "srun-bad", "script_id": "scr-alice-20260801000000-000000001", "agent": "alice", "status": "bogus", "created_at": "t"},
	})
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err == nil {
		t.Fatal("bad row accepted")
	}
	if countRows(t, st, "script_runs") != 0 {
		t.Fatal("partial import")
	}
	if _, ok, _ := st.Meta("handover:script_runs"); ok || core.isDone("script_runs") {
		t.Fatal("mark or done after a failed import")
	}
	if !core.isDone("scripts") || countRows(t, st, "scripts") != 1 {
		t.Fatal("the table before the failure was lost")
	}
}

func TestImportLegacyIntegerConversion(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	core.setRows(t, "scripts", []map[string]any{{
		"id": "s", "agent": "a", "name": "n", "description": "d", "command": "c", "mode": "once",
		"state": "active", "created_at": "t",
	}})
	const bigPID = 9007199254740991 // 2^53-1, the largest exact float64 integer
	core.setRows(t, "script_runs", []map[string]any{{
		"id": "r", "script_id": "s", "agent": "a", "status": "running", "created_at": "t", "pid": bigPID, "cancel_requested": 1,
	}})
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	var pid int64
	var cancel bool
	if err := st.db.QueryRow(`SELECT pid,cancel_requested FROM script_runs WHERE id='r'`).Scan(&pid, &cancel); err != nil || pid != bigPID || !cancel {
		t.Fatalf("pid=%d cancel=%v err=%v", pid, cancel, err)
	}
	for _, bad := range []any{1.5, float64(1 << 60)} {
		if _, err := toInt(bad); err == nil {
			t.Fatalf("toInt(%v) accepted", bad)
		}
	}
}

func TestMetaRoundTrip(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	if _, ok, err := st.Meta("events:cursor"); err != nil || ok {
		t.Fatalf("empty meta: ok=%v err=%v", ok, err)
	}
	for _, v := range []string{"5", "12"} {
		if err := st.SetMeta("events:cursor", v); err != nil {
			t.Fatal(err)
		}
		if got, ok, err := st.Meta("events:cursor"); err != nil || !ok || got != v {
			t.Fatalf("meta = %q ok=%v err=%v, want %q", got, ok, err, v)
		}
	}
}

// A table the core already handed over, with no local mark, cannot be imported
// any more: ImportLegacy names it once in a warning and marks it.
func TestImportLegacyWarnsOnceForATableDoneElsewhere(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	core.setDone("script_runs")
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := context.Background()
	for range 2 {
		if err := st.ImportLegacy(ctx, core, ImportOptions{Log: log}); err != nil {
			t.Fatal(err)
		}
	}
	out := buf.String()
	if strings.Count(out, "level=WARN") != 1 || !strings.Contains(out, "table=script_runs") {
		t.Fatalf("log = %q, want one warning naming script_runs", out)
	}
}
