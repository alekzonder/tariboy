// Package store owns the daemon database. The daemon is the single writer.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"

	_ "modernc.org/sqlite"
)

// Store holds the single writer connection (DB) and a small pool of read-only
// connections (Reader). WAL mode lets those readers run while a write is open.
type Store struct {
	DB   *sql.DB
	read *sql.DB
	path string
}

// readPoolSize is the number of read-only connections for API reads.
const readPoolSize = 4

// Opening the writer switches journal mode, so inspect existing files read-only.
func checkSchema(path string, read *sql.DB) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var empty bool
	if err := read.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM sqlite_schema)").Scan(&empty); err != nil || empty {
		return err
	}
	var supported bool
	err := read.QueryRow(`SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name='0005_modules.sql')
		AND EXISTS(SELECT 1 FROM pragma_table_info('modules') WHERE name='installed_at')`).Scan(&supported)
	if err != nil {
		return fmt.Errorf("incompatible core database, use a fresh base directory: %w", err)
	}
	if !supported {
		return errors.New("incompatible core database, use a fresh base directory")
	}
	return nil
}

func Open(path string) (*Store, error) {
	read, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	read.SetMaxOpenConns(readPoolSize)
	if err := checkSchema(path, read); err != nil {
		read.Close()
		return nil, err
	}
	dsn := "file:" + url.PathEscape(path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		read.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; serialize access to the file
	s := &Store{DB: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		read.Close()
		return nil, err
	}
	s.read = read
	return s, nil
}

// BackupTo writes a consistent copy of the database to dst with VACUUM INTO.
// It uses its own short-lived connection: VACUUM INTO only reads the source,
// so it neither waits for nor blocks the writer connection, and a read-only
// connection cannot create the output file.
func (s *Store) BackupTo(dst string) error {
	if s.path == "" {
		_, err := s.DB.Exec(`VACUUM INTO ?`, dst)
		return err
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(s.path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`VACUUM INTO ?`, dst)
	return err
}

// Reader is the read-only pool for queries that never write, such as the API
// list reads the UI polls. A Store built without Open reads through DB.
func (s *Store) Reader() *sql.DB {
	if s.read != nil {
		return s.read
	}
	return s.DB
}

func (s *Store) Close() error {
	var readErr error
	if s.read != nil {
		readErr = s.read.Close()
	}
	return errors.Join(readErr, s.DB.Close())
}

func (s *Store) ConfigGet(key string) (string, bool, error) {
	var v string
	err := s.DB.QueryRow(`SELECT value FROM daemon_config WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

func (s *Store) ConfigSet(key, value string) error {
	_, err := s.DB.Exec(`INSERT INTO daemon_config(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) AddEvent(agent, kind, dataJSON string) error {
	if dataJSON == "" {
		dataJSON = "{}"
	}
	_, err := s.DB.Exec(`INSERT INTO events(agent, kind, data) VALUES (?, ?, ?)`, agent, kind, dataJSON)
	return err
}
