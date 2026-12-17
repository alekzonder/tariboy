package tasks

import (
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
)

// The question rows of an answer are found by the partial index on the task
// key, not by a scan of the whole notification outbox: the statements run
// inside the task transaction, on the one write connection.
func TestQuestionRowsSearchTheIndex(t *testing.T) {
	t.Parallel()
	st := taskstest.Open(t)
	for _, q := range []struct {
		selectSQL, cond string
		index           string // the index the plan must search by; "" any
	}{
		{`SELECT published_message`, `published_message <> ''`, "idx_task_outbox_question_task"},
		// The rows not sent yet are few: the due index serves them as well.
		{`SELECT notification_id`, `published_at = '' AND channel = ?`, ""},
	} {
		args := []any{"DEV-1"}
		if strings.Contains(q.cond, "?") {
			args = append(args, "user:customer")
		}
		args = append(args, "agent:a", "agent:b")
		rows, err := st.DB.Query(`EXPLAIN QUERY PLAN `+questionRowsSQL(q.selectSQL, q.cond, 2), args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(plan, "\n")
		if strings.Contains(joined, "SCAN task_notification_outbox") || !strings.Contains(joined, "USING INDEX "+q.index) {
			t.Errorf("%s: plan\n%s\nwant a search by index %s", q.selectSQL, joined, q.index)
		}
	}
}
