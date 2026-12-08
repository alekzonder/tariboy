package scripts

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func restartedErr(table string) error {
	return &modkit.CoreError{Status: http.StatusConflict, Code: modproto.CodeHandoverRestarted,
		Msg: "table " + table + " changed its row order since the first page; read it again from the first page"}
}

// compactingCore is the fake core with a compaction between the first and the
// second page of table: the first later page is refused with
// handover_restarted, and the table loses its first row meanwhile, as when the
// core's cursor moved. A pass that kept rows of the refused pass would import
// that row.
type compactingCore struct {
	*fakeCore
	table string

	mu        sync.Mutex
	compacted bool
}

func (c *compactingCore) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	c.mu.Lock()
	compact := table == c.table && after > 0 && !c.compacted
	c.compacted = c.compacted || compact
	c.mu.Unlock()
	if compact {
		c.fakeCore.mu.Lock()
		c.fakeCore.rows[table] = c.fakeCore.rows[table][1:]
		c.fakeCore.record("Handover " + table)
		c.fakeCore.mu.Unlock()
		return modproto.HandoverResponse{}, restartedErr(table)
	}
	return c.fakeCore.Handover(ctx, table, after, limit)
}

// A handover_restarted answer on a later page drops what the pass wrote and
// reads the table again from the first page: every row ends imported once,
// and none of the refused pass is left.
func TestImportLegacyRestartsAPassAfterACompaction(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := &compactingCore{fakeCore: newFakeCore(), table: "script_runs"}
	total := modproto.HandoverDefaultLimit + 5
	core.setRows(t, "scripts", []map[string]any{legacyScript("scr-1")})
	runs := legacyRuns("scr-1", total)
	core.setRows(t, "script_runs", runs)
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, st, "script_runs"); n != total-1 {
		t.Fatalf("imported runs = %d, want %d", n, total-1)
	}
	var dropped int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM script_runs WHERE id = ?`, runs[0]["id"]).Scan(&dropped); err != nil {
		t.Fatal(err)
	}
	if dropped != 0 {
		t.Fatal("a row of the refused pass stayed imported")
	}
	// Two pages of the refused pass, two of the new one.
	if n := core.countCalls("Handover script_runs"); n != 4 {
		t.Fatalf("pages = %d, want 4", n)
	}
	if !core.isDone("script_runs") {
		t.Fatal("script_runs not marked done")
	}
}

// A core that refuses every later page fails the import after three passes,
// with an error naming the table, and nothing of the table is imported.
func TestImportLegacyGivesUpAfterThreeRestarts(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	total := modproto.HandoverDefaultLimit + 5
	core.setRows(t, "scripts", []map[string]any{legacyScript("scr-1")})
	core.setRows(t, "script_runs", legacyRuns("scr-1", total))
	core.pageErrAlways = restartedErr("script_runs")
	err := st.ImportLegacy(context.Background(), core, ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "script_runs") || !modkit.IsHandoverRestarted(err) {
		t.Fatalf("err = %v, want handover_restarted naming script_runs", err)
	}
	if n := core.countCalls("Handover script_runs"); n != 6 {
		t.Fatalf("pages = %d, want 6 (three passes of two pages)", n)
	}
	if n := countRows(t, st, "script_runs"); n != 0 {
		t.Fatalf("runs = %d, want 0", n)
	}
	if _, marked, _ := st.Meta(handoverMetaPrefix + "script_runs"); marked || core.isDone("script_runs") {
		t.Fatal("script_runs marked after the failed passes")
	}
}
