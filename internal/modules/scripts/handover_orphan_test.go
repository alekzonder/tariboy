package scripts

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// A legacy run whose script is missing is skipped with a warning that names
// the run and its script; the other rows are imported and the table is
// marked and confirmed, so the import does not fail on every start.
func TestImportLegacySkipsAnOrphanRun(t *testing.T) {
	t.Parallel()
	st := newImportStore(t)
	core := newFakeCore()
	core.setRows(t, "scripts", []map[string]any{legacyScript("scr-1")})
	runs := legacyRuns("scr-1", 3)
	runs[1]["id"], runs[1]["script_id"] = "srun-orphan", "scr-missing"
	core.setRows(t, "script_runs", runs)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if err := st.ImportLegacy(context.Background(), core, ImportOptions{Log: log}); err != nil {
		t.Fatalf("import with an orphan run: %v", err)
	}
	if n := countRows(t, st, "script_runs"); n != 2 {
		t.Fatalf("imported runs = %d, want the 2 with a script", n)
	}
	var orphans int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM script_runs WHERE id='srun-orphan'`).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("orphan imported: %d %v", orphans, err)
	}
	if _, marked, _ := st.Meta(handoverMetaPrefix + "script_runs"); !marked || !core.isDone("script_runs") {
		t.Fatal("script_runs not marked and confirmed")
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "srun-orphan") || !strings.Contains(out, "scr-missing") {
		t.Fatalf("log = %q, want a warning naming the run and its script", out)
	}
}
