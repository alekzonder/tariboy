package store

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
)

// Check before running even the older migrations so the old binary can
// reopen the copy. Older installations may still have channels or no RRULE.
func (s *Store) backupBeforeScheduler() error {
	var pending, correlation, rules bool
	err := s.DB.QueryRow(`SELECT
 EXISTS(SELECT 1 FROM sqlite_schema WHERE name='schedules') AND
 NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='scheduler_handover'),
 EXISTS(SELECT 1 FROM pragma_table_info('schedules') WHERE name='correlation_id'),
 EXISTS(SELECT 1 FROM pragma_table_info('agents') WHERE name='schedule_rrule')`).Scan(&pending, &correlation, &rules)
	if err != nil || !pending {
		return err
	}
	query := "SELECT EXISTS(SELECT 1 FROM schedules"
	if correlation {
		query += " WHERE coalesce(correlation_id,'')=''"
	}
	query += ")"
	if rules {
		query += " OR EXISTS(SELECT 1 FROM agents WHERE schedule_rrule<>'')"
	}
	var data bool
	if err := s.DB.QueryRow(query).Scan(&data); err != nil || !data {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".pre-scheduler-*.db")
	if err != nil {
		return err
	}
	path := f.Name()
	if err = f.Close(); err == nil {
		err = s.BackupTo(path)
	}
	if err == nil {
		err = verifySchedulerBackup(path, query)
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func verifySchedulerBackup(path, query string) error {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	// Even an empty SQLite file passes integrity_check.
	var data bool
	if err := db.QueryRow(query).Scan(&data); err != nil {
		return err
	}
	if !data {
		return errors.New("backup has no calendar data")
	}
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("backup failed SQLite integrity check")
	}
	return nil
}
