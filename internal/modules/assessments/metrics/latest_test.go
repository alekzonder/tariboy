package metrics

import (
	"context"
	"database/sql"
	"testing"
)

type dev2Assessment struct {
	seq                   int
	iteration, rubric, at string
	score                 int
}

// fixtureAssessingDEV2 is the fixture with assessments of DEV-2, which has
// none there: of an iteration, or of the task when iteration is empty, with
// one score on every axis.
func fixtureAssessingDEV2(t *testing.T, as ...dev2Assessment) *Reader {
	return newFixture(t, func(core, private, local *sql.DB) {
		for _, a := range as {
			exec(t, local, `INSERT INTO assessments(seq, id, created_at, task_key, iteration_id, rubric_version)
				VALUES (?, ?, ?, 'DEV-2', ?, ?)`, a.seq, "as-dev2-"+string(rune('a'+a.seq)), a.at, a.iteration, a.rubric)
			for _, axis := range []string{"image_process", "role", "task_fit"} {
				exec(t, local, `INSERT INTO assessment_axes(assessment_seq, axis, verdict, score) VALUES (?, ?, 'scored', ?)`,
					a.seq, axis, a.score)
			}
		}
	})
}

// wantDEV2Quality checks DEV-2's quality in its task metrics and in the
// report slice of tasks without a workflow, where DEV-2 is the only task.
func wantDEV2Quality(t *testing.T, r *Reader, want MetricsAxisScore) {
	t.Helper()
	m, err := r.Task(context.Background(), "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	q := m.Quality
	if q.ImageProcess != want || q.Role != want || q.TaskFit != want {
		t.Errorf("task quality = %+v; want %+v on every axis", q, want)
	}
	rep, err := r.Report(context.Background(), period())
	if err != nil {
		t.Fatal(err)
	}
	if got := findSlice(t, rep.Workflows, "none", "").Tasks.Quality; got.ImageProcess != want || got.TaskFit != want {
		t.Errorf("report quality = %+v; want %+v", got, want)
	}
}

func TestQualityTakesTheLatestAssessmentOfAnIteration(t *testing.T) {
	t.Parallel()
	r := fixtureAssessingDEV2(t,
		dev2Assessment{10, "it-2a", "iteration-review/1", ts(3, 0, 0), 10},
		dev2Assessment{11, "it-2a", "iteration-review/1", ts(3, 1, 0), 40})
	wantDEV2Quality(t, r, MetricsAxisScore{Avg: 40, Min: 40, Count: 1})
}

func TestQualityTakesTheLatestAssessmentOfATask(t *testing.T) {
	t.Parallel()
	r := fixtureAssessingDEV2(t,
		dev2Assessment{10, "", "task-review/1", ts(3, 0, 0), 10},
		dev2Assessment{11, "", "task-review/1", ts(3, 1, 0), 40})
	wantDEV2Quality(t, r, MetricsAxisScore{Avg: 40, Min: 40, Count: 1})
}

func TestQualityAtEqualTimeTakesTheLatestRubricVersion(t *testing.T) {
	t.Parallel()
	// The winner has the lower seq, so seq alone would pick the loser.
	r := fixtureAssessingDEV2(t,
		dev2Assessment{10, "it-2a", "iteration-review/10", ts(3, 0, 0), 30},
		dev2Assessment{11, "it-2a", "iteration-review/2", ts(3, 0, 0), 90})
	wantDEV2Quality(t, r, MetricsAxisScore{Avg: 30, Min: 30, Count: 1})
}

func TestReportLifetimePrefersCurrentKeyOutsidePeriod(t *testing.T) {
	t.Parallel()
	r := newFixture(t, func(core, private, local *sql.DB) {
		exec(t, private, `INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('DEV-3', 2, ?)`, ts(2, 0, 0))
		// DEV-3 is in progress and has no usage in the report period.
		exec(t, core, `UPDATE ai_requests SET ts = ? WHERE task_id = 'DEV-3'`, ts(11, 0, 0))
		exec(t, local, `INSERT INTO assessments(seq, id, created_at, task_key) VALUES (10, 'dev3-score', ?, 'DEV-3')`, ts(11, 0, 0))
		exec(t, local, `INSERT INTO assessment_axes(assessment_seq, axis, verdict, score) VALUES (10, 'role', 'scored', 70)`)
	})
	rep, err := r.Report(t.Context(), period())
	if err != nil {
		t.Fatal(err)
	}
	s := findSlice(t, rep.Workflows, "none", "").Tasks
	if s.Done != 1 || s.Sum.Tokens.Input != 30 || s.Quality.Role.Count != 0 {
		t.Errorf("lifetime metrics for DEV-2 = %+v", s)
	}
	m, err := r.Task(t.Context(), "DEV-3")
	if err != nil || m.Key != "DEV-3" || m.Usage.Tokens.Input != 5 || m.Quality.Role != (MetricsAxisScore{Avg: 70, Min: 70, Count: 1}) {
		t.Fatalf("current key = %+v, %v", m, err)
	}
}
