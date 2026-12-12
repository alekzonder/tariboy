// Package maintenance runs the daemon's nightly database upkeep: a consistent
// backup of the whole tariboyd.db, then archiving and pruning of agent
// iterations past their retention policies, then deletion of data older than
// the retention period and of chat history older than the chat retention
// period, then an optional VACUUM that returns the freed space.
// Cleanup never runs without a fresh backup.
package maintenance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tidy"
)

// Settings is the operator policy, persisted as JSON in daemon_config.
type Settings struct {
	Enabled       bool   `json:"enabled"`
	Time          string `json:"time"` // HH:MM, daemon host local time
	KeepBackups   int    `json:"keep_backups"`
	RetentionDays int    `json:"retention_days"` // 0 = never delete
	// ChatRetentionDays expires closed letters (all mail history) sooner than
	// RetentionDays; 0 leaves them to RetentionDays.
	ChatRetentionDays   int  `json:"chat_retention_days"`
	Compact             bool `json:"compact"`
	CompactThresholdPct int  `json:"compact_threshold_pct"`
}

// MinRetentionDays keeps every Usage row the calendar-month budget window
// can still count.
const MinRetentionDays = 31

func DefaultSettings() Settings {
	return Settings{Enabled: true, Time: "03:00", KeepBackups: 7, RetentionDays: 90, ChatRetentionDays: 7, Compact: true, CompactThresholdPct: 10}
}

func (s Settings) Validate() error {
	if _, err := time.Parse("15:04", s.Time); err != nil || len(s.Time) != 5 {
		return fmt.Errorf("time must be HH:MM, got %q", s.Time)
	}
	if s.KeepBackups < 1 {
		return errors.New("keep_backups must be >= 1")
	}
	if s.RetentionDays < 0 || (s.RetentionDays > 0 && s.RetentionDays < MinRetentionDays) {
		return fmt.Errorf("retention_days must be 0 (keep everything) or >= %d", MinRetentionDays)
	}
	if s.ChatRetentionDays < 0 {
		return errors.New("chat_retention_days must be >= 0")
	}
	if s.CompactThresholdPct < 0 || s.CompactThresholdPct > 100 {
		return errors.New("compact_threshold_pct must be between 0 and 100")
	}
	return nil
}

// Result describes one run; the latest is persisted in daemon_config.
type Result struct {
	StartedAt  string           `json:"started_at"`
	FinishedAt string           `json:"finished_at"`
	Trigger    string           `json:"trigger"`
	Backup     string           `json:"backup"`
	Deleted    map[string]int64 `json:"deleted"`
	SizeBefore int64            `json:"size_before"`
	SizeAfter  int64            `json:"size_after"`
	Compacted  bool             `json:"compacted"`
	Error      string           `json:"error,omitempty"`
}

var ErrBusy = errors.New("maintenance is already running")

const (
	settingsKey = "maintenance"
	resultKey   = "maintenance_last_run"
	backupStamp = "20060102T150405Z"
	// pollInterval bounds how late a slot is noticed; timers stop during
	// system sleep, so the loop re-reads the wall clock instead of trusting
	// one long timer.
	pollInterval = time.Minute
	// lateGrace is how late a slot may still run; a later wake (a laptop
	// resuming at noon) skips it, as missed runs are not caught up.
	lateGrace = 15 * time.Minute
)

type Service struct {
	// OperationsDir is <base-dir>/operations, where each operation keeps its
	// log as <id>.log; the log of a purged operation is removed after the
	// purge commits. Empty leaves operation logs alone.
	OperationsDir string
	// PruneIterations archives and prunes agent iterations per their
	// retention policies after the backup and returns how many it pruned.
	// Nil skips the step.
	PruneIterations func() (int64, error)
	// Modules writes the modules' snapshots after the database backup; nil
	// means no modules.
	Modules ModuleSnapshotter
	// Nightly runs module cleanup outside any core transaction. Providers
	// may return committed counts alongside an error.
	Nightly func(days int, cutoff time.Time) (map[string]int64, error)

	st        *store.Store
	backupDir string
	now       func() time.Time
	log       *slog.Logger
	mu        sync.Mutex
	wake      chan struct{}
}

func New(st *store.Store, backupDir string, now func() time.Time, log *slog.Logger) *Service {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, backupDir: backupDir, now: now, log: log, wake: make(chan struct{}, 1)}
}

func (s *Service) Settings() (Settings, error) {
	out := DefaultSettings()
	v, ok, err := s.st.ConfigGet(settingsKey)
	if err != nil || !ok {
		return out, err
	}
	return out, json.Unmarshal([]byte(v), &out)
}

func (s *Service) SetSettings(v Settings) error {
	if err := v.Validate(); err != nil {
		return err
	}
	b, _ := json.Marshal(v)
	if err := s.st.ConfigSet(settingsKey, string(b)); err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) LastResult() (*Result, error) {
	v, ok, err := s.st.ConfigGet(resultKey)
	if err != nil || !ok {
		return nil, err
	}
	var r Result
	return &r, json.Unmarshal([]byte(v), &r)
}

// Run performs backup -> cleanup -> compaction now. The persisted result
// records any failures of the run.
func (s *Service) Run() (Result, error) { return s.run("manual") }

func (s *Service) run(trigger string) (Result, error) {
	if !s.mu.TryLock() {
		return Result{}, ErrBusy
	}
	defer s.mu.Unlock()
	res := Result{StartedAt: store.FormatTime(s.now()), Trigger: trigger, Deleted: map[string]int64{}}
	err := s.runLocked(&res)
	if err != nil {
		res.Error = err.Error()
		s.log.Warn("maintenance run", "err", err)
	}
	res.FinishedAt = store.FormatTime(s.now())
	if b, jerr := json.Marshal(res); jerr == nil {
		if cerr := s.st.ConfigSet(resultKey, string(b)); cerr != nil && err == nil {
			err = cerr
		}
	}
	return res, err
}

func (s *Service) runLocked(res *Result) error {
	set, err := s.Settings()
	if err != nil {
		return err
	}
	if res.SizeBefore, err = s.size(); err != nil {
		return err
	}
	res.SizeAfter = res.SizeBefore
	stamp := s.now().UTC().Format(backupStamp)
	if res.Backup, err = s.backup(set.KeepBackups, stamp); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	s.snapshotModules(set.KeepBackups, stamp)
	var errs []error
	if s.PruneIterations != nil {
		n, err := s.PruneIterations()
		res.Deleted["iterations"] = n
		if err != nil {
			errs = append(errs, fmt.Errorf("iterations: %w", err))
		}
	}
	// Messages expire at the more recent of the two cutoffs.
	now := s.now().UTC()
	var cutoff, msgCutoff time.Time
	if set.RetentionDays > 0 {
		cutoff = now.AddDate(0, 0, -set.RetentionDays)
		msgCutoff = cutoff
	}
	if c := now.AddDate(0, 0, -set.ChatRetentionDays); set.ChatRetentionDays > 0 && c.After(msgCutoff) {
		msgCutoff = c
	}
	if !cutoff.IsZero() && s.Nightly != nil {
		deleted, err := s.Nightly(set.RetentionDays, cutoff)
		maps.Copy(res.Deleted, deleted)
		errs = append(errs, err)
	}
	if !msgCutoff.IsZero() {
		errs = append(errs, s.cleanup(cutoff, msgCutoff, res.Deleted))
	}
	if set.Compact {
		res.Compacted, err = s.compact(set.CompactThresholdPct)
		errs = append(errs, err)
	}
	if res.SizeAfter, err = s.size(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// size is the logical database size: page_count * page_size.
func (s *Service) size() (int64, error) {
	var pages, pageSize int64
	if err := s.st.DB.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, err
	}
	err := s.st.DB.QueryRow(`PRAGMA page_size`).Scan(&pageSize)
	return pages * pageSize, err
}

// backup writes a consistent copy with VACUUM INTO while the daemon keeps
// running, named by stamp, then keeps only the newest keep backups.
func (s *Service) backup(keep int, stamp string) (string, error) {
	if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(s.backupDir, 0o700); err != nil {
		return "", err
	}
	name := "tariboyd-" + stamp + ".db"
	final := filepath.Join(s.backupDir, name)
	tmp := final + ".partial"
	// Leftovers of interrupted runs are never valid backups.
	if stale, _ := filepath.Glob(filepath.Join(s.backupDir, "*.partial")); len(stale) > 0 {
		for _, f := range stale {
			tidy.Remove(nil, f)
		}
	}
	if err := s.st.BackupTo(tmp); err != nil {
		tidy.Remove(nil, tmp)
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	matches, err := filepath.Glob(filepath.Join(s.backupDir, "tariboyd-*.db"))
	if err != nil {
		return final, err
	}
	// Rotate only files this service named, never an operator's own copy.
	var all []string
	for _, f := range matches {
		stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "tariboyd-"), ".db")
		if _, err := time.Parse(backupStamp, stamp); err == nil {
			all = append(all, f)
		}
	}
	sort.Strings(all) // UTC timestamps sort chronologically
	for _, old := range all[:max(0, len(all)-keep)] {
		if err := os.Remove(old); err != nil {
			return final, err
		}
	}
	return final, nil
}

// cleanup deletes each category in its own transaction, so one failure rolls
// back only that category. Mail uses msgCutoff; a zero cutoff deletes
// nothing else.
func (s *Service) cleanup(cutoffAt, msgCutoffAt time.Time, deleted map[string]int64) error {
	var errs []error
	cutoff, msgCutoff := store.FormatTime(cutoffAt), store.FormatTime(msgCutoffAt)
	step := func(name string, fn func(tx *sql.Tx) (int64, error)) bool {
		tx, err := s.st.DB.Begin()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return false
		}
		n, err := fn(tx)
		if err == nil {
			err = tx.Commit()
		} else {
			tidy.Log(s.log, "maintenance step rollback failed", tx.Rollback(), "step", name)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return false
		}
		deleted[name] = n
		return true
	}
	simple := func(q string) func(tx *sql.Tx) (int64, error) {
		return func(tx *sql.Tx) (int64, error) {
			r, err := tx.Exec(q, cutoff)
			if err != nil {
				return 0, err
			}
			return r.RowsAffected()
		}
	}
	if cutoffAt.IsZero() {
		step("mail", func(tx *sql.Tx) (int64, error) { return purgeMail(tx, msgCutoff) })
		return errors.Join(errs...)
	}
	step("ai_requests", func(tx *sql.Tx) (int64, error) {
		// A rolling budget sums spend over its own period, which may be
		// longer than the retention period; keep what it can still count.
		aiCutoff := cutoff
		var longest int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(period_s),0) FROM budgets`).Scan(&longest); err != nil {
			return 0, err
		}
		if c := store.FormatTime(s.now().Add(-time.Duration(longest) * time.Second)); longest > 0 && c < aiCutoff {
			aiCutoff = c
		}
		r, err := tx.Exec(`DELETE FROM ai_requests WHERE ts < ?`, aiCutoff)
		if err != nil {
			return 0, err
		}
		return r.RowsAffected()
	})
	step("mail", func(tx *sql.Tx) (int64, error) { return purgeMail(tx, msgCutoff) })
	var operationIDs []int64
	if step("operations", func(tx *sql.Tx) (n int64, err error) {
		operationIDs, err = purgeOperations(tx, cutoff)
		return int64(len(operationIDs)), err
	}) {
		errs = append(errs, s.removeOperationLogs(operationIDs))
	}
	step("events", simple(`DELETE FROM events WHERE ts < ?`))
	step("module_events", simple(`DELETE FROM module_events WHERE ts < ?`))
	// Axes and violations go with their assessment by ON DELETE CASCADE.
	step("assessments", simple(`DELETE FROM assessments WHERE created_at < ?`))
	return errors.Join(errs...)
}

// purgeOperations removes the operations that finished before cutoff and
// returns their ids. A running operation is never removed.
func purgeOperations(tx *sql.Tx, cutoff string) ([]int64, error) {
	rows, err := tx.Query(`DELETE FROM operations WHERE status <> 'running' AND finished_at <> '' AND finished_at < ? RETURNING id`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// removeOperationLogs removes the log files of purged operations.
func (s *Service) removeOperationLogs(ids []int64) error {
	if s.OperationsDir == "" {
		return nil
	}
	var errs []error
	for _, id := range ids {
		if err := os.Remove(filepath.Join(s.OperationsDir, fmt.Sprintf("%d.log", id))); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("log of operation %d: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// purgeMail removes closed letters (answered, archived, read or dead) older
// than cutoff. Open letters and letters to a module address (a task queue is
// one) the module has not received yet are never deleted.
func purgeMail(tx *sql.Tx, cutoff string) (int64, error) {
	r, err := tx.Exec(`DELETE FROM mail WHERE created_at < ? AND (answered_at <> '' OR dead_at <> '')
		AND NOT `+mail.UndeliveredSQL, cutoff)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// compact runs VACUUM when at least thresholdPct of pages are free, then
// truncates the WAL. The daemon's single connection waits meanwhile.
func (s *Service) compact(thresholdPct int) (bool, error) {
	var free, pages int64
	if err := s.st.DB.QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		return false, err
	}
	if err := s.st.DB.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		return false, err
	}
	if pages == 0 || free == 0 || free*100 < int64(thresholdPct)*pages {
		return false, nil
	}
	// The store counts the compaction: a legacy table handover that pages by
	// rowid across it starts again from the first page.
	if err := s.st.Compact(); err != nil {
		return false, err
	}
	if _, err := s.st.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return true, fmt.Errorf("wal checkpoint: %w", err)
	}
	return true, nil
}

// nextRun is the first HH:MM strictly after now, in now's location.
func nextRun(now time.Time, hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// Loop runs the scheduled maintenance until ctx ends. It polls the wall
// clock, so a slot is honored across system sleep, and a settings change
// re-plans the next slot. A slot noticed more than lateGrace late is skipped.
func (s *Service) Loop(ctx context.Context, after func(time.Duration) <-chan time.Time) {
	if after == nil {
		after = time.After
	}
	var planned time.Time
	for {
		set, err := s.Settings()
		if err != nil {
			s.log.Warn("maintenance settings", "err", err)
			set = DefaultSettings()
		}
		if planned.IsZero() {
			planned = nextRun(s.now(), set.Time)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			planned = time.Time{}
			continue
		case <-after(pollInterval):
		}
		now := s.now()
		if now.Before(planned) {
			continue
		}
		if set.Enabled && now.Sub(planned) <= lateGrace {
			_, _ = s.run("scheduled")
		}
		planned = nextRun(maxTime(now, planned), set.Time)
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
