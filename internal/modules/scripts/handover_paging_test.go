package scripts

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// legacyRuns returns n finished runs of script, shaped like the daemon's rows.
func legacyRuns(script string, n int) []map[string]any {
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = map[string]any{"id": fmt.Sprintf("srun-alice-%09d", i), "script_id": script, "agent": "alice",
			"status": "succeeded", "cancel_requested": 0, "pid": nil, "exit_code": 0,
			"created_at": "2026-08-01T00:00:00.000000000Z", "started_at": nil, "finished_at": nil, "log_path": ""}
	}
	return rows
}

func legacyScript(id string) map[string]any {
	return map[string]any{"id": id, "agent": "alice", "name": "watch", "description": "d",
		"command": "poll", "mode": "once", "interval_seconds": nil,
		"state": "completed", "created_at": "2026-08-01T00:00:00.000000000Z", "next_run_at": nil}
}

// A table larger than one page is read page by page, each page within the
// core's limit, and imported completely.
func TestImportLegacyPagesThroughALargeTable(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 100k rows")
	}
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	const total = 100_000
	core.setRows(t, "scripts", []map[string]any{legacyScript("scr-1")})
	core.setRows(t, "script_runs", legacyRuns("scr-1", total))
	start := time.Now()
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 60*time.Second {
		t.Fatalf("import took %s", d)
	}
	if n := countRows(t, st, "script_runs"); n != total {
		t.Fatalf("imported runs = %d, want %d", n, total)
	}
	if n := core.countCalls("Handover script_runs"); n != total/modproto.HandoverDefaultLimit {
		t.Fatalf("pages = %d, want %d", n, total/modproto.HandoverDefaultLimit)
	}
	for _, limit := range core.pageLimits {
		if limit < 1 || limit > modproto.HandoverMaxLimit {
			t.Fatalf("page limit %d outside 1..%d", limit, modproto.HandoverMaxLimit)
		}
	}
	if !core.isDone("script_runs") {
		t.Fatal("script_runs not marked done")
	}
}

// A failure on a later page leaves nothing of the table imported and no
// mark: the rows of every page and the mark commit together. The next import
// takes the whole table.
func TestImportLegacyPageErrorImportsNothing(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	total := modproto.HandoverDefaultLimit + 5
	core.setRows(t, "scripts", []map[string]any{legacyScript("scr-1")})
	core.setRows(t, "script_runs", legacyRuns("scr-1", total))
	core.pageErr = errors.New("page lost")
	err := st.ImportLegacy(context.Background(), core, ImportOptions{})
	if err == nil {
		t.Fatal("import succeeded with a failed page")
	}
	if n := countRows(t, st, "script_runs"); n != 0 {
		t.Fatalf("runs after a failed page = %d, want 0", n)
	}
	if _, marked, _ := st.Meta(handoverMetaPrefix + "script_runs"); marked || core.isDone("script_runs") {
		t.Fatal("script_runs marked after a failed page")
	}
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, st, "script_runs"); n != total {
		t.Fatalf("runs after the retry = %d, want %d", n, total)
	}
}
