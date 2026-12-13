package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

// MetricsSnapshot reads task metadata and history at the same point in time.
func (s *Service) MetricsSnapshot(ctx context.Context, req taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return taskproto.MetricsSnapshotResponse{}, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only

	tasks, err := metricsSnapshotTasks(ctx, tx, req)
	if err != nil {
		return taskproto.MetricsSnapshotResponse{}, err
	}
	if len(tasks) > 0 {
		if err := loadMetricsTaskHistory(ctx, tx, tasks); err != nil {
			return taskproto.MetricsSnapshotResponse{}, err
		}
	}
	workflows := []taskproto.MetricsWorkflowVersion{}
	err = readMetricsRows(ctx, tx, `SELECT name, version, digest FROM task_workflow_images ORDER BY digest`,
		func(row *sql.Rows) error {
			var workflow taskproto.MetricsWorkflowVersion
			if err := row.Scan(&workflow.Name, &workflow.Version, &workflow.Digest); err != nil {
				return err
			}
			workflows = append(workflows, workflow)
			return nil
		})
	if err != nil {
		return taskproto.MetricsSnapshotResponse{}, err
	}
	return taskproto.MetricsSnapshotResponse{Tasks: tasks, Workflows: workflows}, nil
}

func metricsSnapshotTasks(ctx context.Context, tx *sql.Tx, req taskproto.MetricsSnapshotRequest) ([]taskproto.MetricsTaskSnapshot, error) {
	const columns = `id, task_key, title, status, customer, COALESCE(workflow_digest, ''), started_at, completed_at`
	var query string
	var args []any
	if key := strings.TrimSpace(req.Key); key != "" {
		query = `SELECT ` + columns + ` FROM tasks WHERE id = (
			SELECT id FROM tasks WHERE task_key = ?
			UNION ALL SELECT task_id FROM task_key_aliases WHERE old_key = ? LIMIT 1
		)`
		args = []any{key, key}
	} else {
		// One JSON array keeps report keys within SQLite's bind limit.
		keys, err := json.Marshal(req.TaskKeys)
		if err != nil {
			return nil, err
		}
		query = `WITH keys AS (SELECT value FROM json_each(?))
			SELECT ` + columns + ` FROM tasks
			WHERE (status = 'done' AND completed_at >= ? AND completed_at < ?)
				OR id IN (
					SELECT t.id FROM keys k JOIN tasks t ON t.task_key = k.value
					UNION ALL
					SELECT a.task_id FROM keys k JOIN task_key_aliases a ON a.old_key = k.value
				)
			ORDER BY id`
		args = []any{string(keys), req.Since, req.Until}
	}
	tasks := []taskproto.MetricsTaskSnapshot{}
	err := readMetricsRows(ctx, tx, query, func(row *sql.Rows) error {
		task := taskproto.MetricsTaskSnapshot{
			Aliases: []string{}, Visits: []taskproto.MetricsVisit{}, Changes: []taskproto.MetricsStatusChange{},
		}
		if err := row.Scan(&task.ID, &task.Key, &task.Title, &task.Status, &task.Customer, &task.WorkflowDigest,
			&task.StartedAt, &task.CompletedAt); err != nil {
			return err
		}
		tasks = append(tasks, task)
		return nil
	}, args...)
	return tasks, err
}

func loadMetricsTaskHistory(ctx context.Context, tx *sql.Tx, tasks []taskproto.MetricsTaskSnapshot) error {
	ids := make([]int64, len(tasks))
	byID := make(map[int64]*taskproto.MetricsTaskSnapshot, len(tasks))
	for i := range tasks {
		id := tasks[i].ID
		ids[i], byID[id] = id, &tasks[i]
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return err
	}

	const selected = ` IN (SELECT value FROM json_each(?))`
	queries := []struct {
		sql  string
		scan func(*sql.Rows) error
	}{
		// A current key shadows an alias even when its task is outside the snapshot.
		{`SELECT a.old_key, a.task_id FROM task_key_aliases a WHERE a.task_id` + selected + `
			AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.task_key = a.old_key) ORDER BY a.old_key`,
			func(row *sql.Rows) error {
				var key string
				var id int64
				if err := row.Scan(&key, &id); err != nil {
					return err
				}
				task := byID[id]
				task.Aliases = append(task.Aliases, key)
				return nil
			}},
		{`SELECT task_id, status_id, outcome, workflow_digest, entered_at, left_at, rejected_requests FROM task_status_visits
			WHERE task_id` + selected + ` ORDER BY task_id, sequence`,
			func(row *sql.Rows) error {
				var id int64
				var visit taskproto.MetricsVisit
				if err := row.Scan(&id, &visit.Status, &visit.Outcome, &visit.WorkflowDigest, &visit.EnteredAt, &visit.LeftAt, &visit.RejectedRequests); err != nil {
					return err
				}
				task := byID[id]
				task.Visits = append(task.Visits, visit)
				return nil
			}},
		{`SELECT task_id, CASE WHEN kind IN ('task.created', 'task.imported') THEN COALESCE(json_extract(payload, '$.status'), 'open')
				ELSE json_extract(payload, '$.status') END, created_at
			FROM task_events WHERE task_id` + selected + ` AND json_valid(payload)
				AND (kind IN ('task.created', 'task.imported') OR json_type(payload, '$.status') = 'text') ORDER BY sequence`,
			func(row *sql.Rows) error {
				var id int64
				var change taskproto.MetricsStatusChange
				if err := row.Scan(&id, &change.Status, &change.CreatedAt); err != nil {
					return err
				}
				task := byID[id]
				task.Changes = append(task.Changes, change)
				return nil
			}},
		// Resolved waits still count toward the historical question total.
		{`SELECT w.task_id, COUNT(*) FROM task_waiting_for w JOIN tasks t ON t.id = w.task_id
			WHERE w.task_id` + selected + ` AND w.expected_principal = t.customer GROUP BY w.task_id`,
			func(row *sql.Rows) error {
				var id, count int64
				if err := row.Scan(&id, &count); err != nil {
					return err
				}
				byID[id].CustomerQuestions = count
				return nil
			}},
	}
	for _, query := range queries {
		if err := readMetricsRows(ctx, tx, query.sql, query.scan, string(idsJSON)); err != nil {
			return err
		}
	}
	return nil
}

func readMetricsRows(ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) error, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
