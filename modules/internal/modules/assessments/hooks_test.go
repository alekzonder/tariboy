package assessments

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestAssessmentSnapshot(t *testing.T) {
	t.Parallel()
	h := startModule(t, t.TempDir(), &testCore{}).Handler()
	added := result[assessment.AssessmentShowResult](t, h, "/tools/assessment/add", addBody).Assessment
	const path = "/hooks/data.snapshot"
	checkError(t, call(h, path, `{"dir":"relative"}`, ""), 400, "bad_request", "snapshot directory must be absolute")
	dir := t.TempDir()
	body := fmt.Sprintf(`{"dir":%q}`, dir)
	target := filepath.Join(dir, "assessments.db")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if rec := call(h, path, body, ""); rec.Code == 200 {
		t.Fatal("overwrote an empty target")
	}
	if info, err := os.Stat(target); err != nil || info.Size() != 0 {
		t.Fatalf("target changed: %v, %v", info, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	result[struct{}](t, h, path, body)
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot: %v, %v", info, err)
	}
	reopened := startModule(t, dir, &testCore{}).Handler()
	got := result[assessment.AssessmentShowResult](t, reopened, "/tools/assessment/show/"+added.ID, "").Assessment
	if got.ID != added.ID || len(got.Axes) != 3 || len(got.Violations) != 1 {
		t.Fatalf("reopened assessment: %+v", got)
	}
}

func TestAssessmentNightly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := startModule(t, dir, &testCore{}).Handler()
	db, err := sql.Open("sqlite", filepath.Join(dir, "assessments.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, at := range []string{"2026-03-01T00:00:00.000000000Z", "2026-03-01T00:00:00.000000001Z", "2026-03-01T00:00:00.000000002Z"} {
		added := result[assessment.AssessmentShowResult](t, h, "/tools/assessment/add", addBody).Assessment
		if _, err := db.Exec("UPDATE assessments SET created_at=? WHERE id=?", at, added.ID); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/hooks/maintenance.nightly"
	const cutoff = `"cutoff":"2026-03-01T00:00:00.000000001Z"`
	checkError(t, call(h, path, `{"retention_days":0,`+cutoff+`}`, ""), 400, "bad_request", "positive retention_days and nonzero cutoff required")
	checkRows(t, db, 3)
	for _, want := range []int64{1, 0} {
		res := result[modproto.MaintenanceNightlyResponse](t, h, path, `{"retention_days":90,`+cutoff+`}`)
		n, ok := res.Deleted["assessments"]
		if !ok || n != want || len(res.Deleted) != 1 || res.Error != "" {
			t.Fatalf("nightly = %+v, want %d", res, want)
		}
		checkRows(t, db, 2)
	}
}

func checkRows(t *testing.T, db *sql.DB, n int) {
	t.Helper()
	var assessments, axes, violations int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM assessments),(SELECT count(*) FROM assessment_axes),(SELECT count(*) FROM assessment_violations)`).Scan(&assessments, &axes, &violations); err != nil {
		t.Fatal(err)
	}
	if assessments != n || axes != 3*n || violations != n {
		t.Fatalf("assessments=%d axes=%d violations=%d, want %d complete rows", assessments, axes, violations, n)
	}
}
