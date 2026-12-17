package store

import "testing"

func TestCoreHasNoAssessmentTables(t *testing.T) {
	t.Parallel()
	s := open(t)
	for _, table := range []string{"assessments", "assessment_axes", "assessment_violations"} {
		var n int
		if err := s.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE name = ?", table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("core still creates %s", table)
		}
	}
}
