package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// CleanupExpired reports only committed counts. Each category commits
// independently, and file removal follows the task transaction.
func (s *TaskService) CleanupExpired(ctx context.Context, cutoff time.Time) (map[string]int64, error) {
	if cutoff.IsZero() {
		return nil, errors.New("task cleanup requires a cutoff")
	}
	before := modkit.FormatTime(cutoff)
	deleted := make(map[string]int64)
	var errs []error
	step := func(name string, purge func(*sql.Tx) (int64, error)) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		n, err := purge(tx)
		if err == nil {
			err = tx.Commit()
		} else if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			s.logger().Warn("maintenance step rollback failed", "step", name, "err", rollbackErr)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		deleted[name] = n
	}
	var keys []string
	step("tasks", func(tx *sql.Tx) (int64, error) {
		var err error
		keys, err = purgeTasks(ctx, tx, before)
		return int64(len(keys)), err
	})
	if deleted["tasks"] > 0 {
		s.markLimitsChanged()
		s.signal()
		errs = append(errs, s.removeTaskFiles(keys))
	}
	step("task_idempotency", func(tx *sql.Tx) (int64, error) {
		result, err := tx.ExecContext(ctx, `DELETE FROM task_idempotency WHERE created_at < ?`, before)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	})
	return deleted, errors.Join(errs...)
}

// purgeTasks removes whole task trees whose every node is done or cancelled
// before cutoff and has no running script. A tree related to a retained
// task is kept. The returned keys identify the directories to remove.
func purgeTasks(ctx context.Context, tx *sql.Tx, cutoff string) ([]string, error) {
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS purge_tasks(id INTEGER PRIMARY KEY, root INTEGER NOT NULL)`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM purge_tasks`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO purge_tasks(id, root)
		 WITH RECURSIVE tree(id, root) AS (
		   SELECT id, id FROM tasks WHERE parent_id IS NULL
		   UNION ALL SELECT t.id, tree.root FROM tasks t JOIN tree ON t.parent_id = tree.id)
		 SELECT tree.id, tree.root FROM tree WHERE tree.root NOT IN (
		   SELECT tree.root FROM tree JOIN tasks t ON t.id = tree.id
		   WHERE t.status NOT IN ('done','cancelled') OR t.completed_at = '' OR t.completed_at >= ?
		      OR EXISTS (SELECT 1 FROM task_script_runs r WHERE r.task_id = t.id
		                 AND r.state IN ('pending', 'running') AND r.state = 'running'))`, cutoff); err != nil {
		return nil, err
	}
	// Drop trees linked to a kept task until stable: dropping one tree can
	// strand another that was only linked to it.
	for {
		r, err := tx.ExecContext(ctx, `DELETE FROM purge_tasks WHERE root IN (
			SELECT p.root FROM task_relations r
			JOIN purge_tasks p ON p.id IN (r.source_id, r.target_id)
			WHERE r.source_id NOT IN (SELECT id FROM purge_tasks) OR r.target_id NOT IN (SELECT id FROM purge_tasks))`)
		if err != nil {
			return nil, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			break
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.task_key FROM tasks t JOIN purge_tasks p ON p.id = t.id ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	const in = ` IN (SELECT id FROM purge_tasks)`
	for _, q := range []string{
		`DELETE FROM task_waiting_for WHERE task_id` + in,
		`DELETE FROM task_comments WHERE task_id` + in,
		`DELETE FROM task_notification_outbox WHERE event_sequence IN (SELECT sequence FROM task_events WHERE task_id` + in + `)`,
		`DELETE FROM task_events WHERE task_id` + in,
		`DELETE FROM task_relations WHERE source_id` + in + ` OR target_id` + in,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return nil, err
		}
	}
	// parent_id is ON DELETE RESTRICT, which SQLite checks per row, so
	// delete leaves first, one tree level per statement.
	var total int64
	for {
		r, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE id`+in+` AND NOT EXISTS (SELECT 1 FROM tasks c WHERE c.parent_id = tasks.id)`)
		if err != nil {
			return nil, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			if total != int64(len(keys)) {
				return nil, fmt.Errorf("deleted %d of %d selected tasks", total, len(keys))
			}
			return keys, nil
		}
		total += n
	}
}

// removeTaskFiles removes the directories of purged tasks. A key that is not a
// single local path element is refused, never joined into a path.
func (s *TaskService) removeTaskFiles(keys []string) error {
	if s.runBaseDir == "" {
		return nil
	}
	var errs []error
	for _, key := range keys {
		if !IsTaskDirKey(key) {
			s.logger().Warn("maintenance keeps the files of a purged task whose key is not a directory name", "task", key)
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.runBaseDir, "tasks", key)); err != nil {
			errs = append(errs, fmt.Errorf("task files of %s: %w", key, err))
		}
	}
	return errors.Join(errs...)
}
