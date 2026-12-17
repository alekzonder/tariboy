// Package operationkit manages durable, detached work on a caller-owned SQLite connection.
package operationkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

type Policy struct {
	Workers, Capacity        int
	HistoryAge, LogsAge      time.Duration
	MaxBytes, OperationBytes int64
}

type Store struct {
	db        *sql.DB
	dir       string
	policy    Policy
	files     sync.Mutex
	overLimit bool
	retry     chan struct{}
	root      *os.Root
	failures  sync.Map // operation ID to time of failed terminal write
	cursors   [64]cursor
}

type Operation struct {
	ID         int64           `json:"id"`
	Kind       string          `json:"kind"`
	Title      string          `json:"title"`
	Initiator  string          `json:"initiator"`
	Executor   string          `json:"executor"`
	RequestID  string          `json:"request_id,omitempty"`
	Status     string          `json:"status"`
	Stage      string          `json:"stage,omitempty"`
	Seq        int64           `json:"seq"`
	Created    time.Time       `json:"created"`
	Started    time.Time       `json:"started,omitzero"`
	Finished   time.Time       `json:"finished,omitzero"`
	Result     json.RawMessage `json:"result,omitempty"`
	Diagnostic json.RawMessage `json:"diagnostic,omitempty"`
	LogIssue   string          `json:"log_issue,omitempty"`
	sizes      [2]int64
	owners     [3]string
}

const schema = `CREATE TABLE IF NOT EXISTS operations (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT, title TEXT, initiator TEXT, executor TEXT, request_id TEXT,
 status TEXT, stage TEXT DEFAULT '', seq INTEGER DEFAULT 0,
 created INTEGER, started INTEGER DEFAULT 0, finished INTEGER DEFAULT 0,
 result BLOB, diagnostic BLOB, issue TEXT DEFAULT '', events INTEGER DEFAULT 0, output INTEGER DEFAULT 0, dir_id TEXT DEFAULT '', events_id TEXT DEFAULT '', output_id TEXT DEFAULT ''
)`

func Open(db *sql.DB, dir string, p Policy) (*Store, error) {
	if p.Workers == 0 {
		p.Workers = 4
	}
	if p.Capacity == 0 {
		p.Capacity = 32
	}
	if p.HistoryAge == 0 {
		p.HistoryAge = 90 * 24 * time.Hour
	}
	if p.LogsAge == 0 {
		p.LogsAge = 30 * 24 * time.Hour
	}
	if p.MaxBytes == 0 {
		p.MaxBytes = 1_000_000_000
	}
	if p.OperationBytes == 0 {
		p.OperationBytes = 50_000_000
	}
	if db == nil || p.Workers < 1 || p.Capacity < 1 || p.HistoryAge < 0 || p.LogsAge < 0 || p.MaxBytes < 1 || p.OperationBytes < 1 {
		return nil, errors.New("invalid operation policy or database")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("operations requires a private directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, errJournal
	}
	if _, err = db.Exec(schema); err == nil {
		_, err = db.Exec(`UPDATE operations SET status='interrupted',finished=?,diagnostic=? WHERE status IN ('queued','running')`, time.Now().UnixNano(), []byte(`{"code":"operation.interrupted","hint":"Inspect for published changes before retrying."}`))
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return &Store{db: db, root: root, dir: dir, policy: p, retry: make(chan struct{}, 1)}, nil
}

func (s *Store) Close() error { return s.root.Close() }

const columns = `SELECT id,kind,title,initiator,executor,request_id,status,stage,seq,created,started,finished,result,diagnostic,issue,events,output,dir_id,events_id,output_id FROM operations `

func (s *Store) scan(row interface{ Scan(...any) error }) (Operation, error) {
	var o Operation
	var created, started, finished int64
	var result, diagnostic []byte
	err := row.Scan(&o.ID, &o.Kind, &o.Title, &o.Initiator, &o.Executor, &o.RequestID, &o.Status, &o.Stage, &o.Seq, &created, &started, &finished, &result, &diagnostic, &o.LogIssue, &o.sizes[0], &o.sizes[1], &o.owners[0], &o.owners[1], &o.owners[2])
	o.Result, o.Diagnostic = result, diagnostic
	o.Created = time.Unix(0, created).UTC()
	if started != 0 {
		o.Started = time.Unix(0, started).UTC()
	}
	if finished != 0 {
		o.Finished = time.Unix(0, finished).UTC()
	}
	if when, failed := s.failures.Load(o.ID); failed && o.Finished.IsZero() {
		o.Status = "interrupted"
		o.Finished = when.(time.Time)
		o.Diagnostic = json.RawMessage(`{"code":"operation.storage_error","hint":"The result could not be saved. Inspect for published changes before retrying."}`)
	}
	return o, err
}

func (s *Store) Get(ctx context.Context, id int64) (Operation, error) {
	s.files.Lock()
	defer s.files.Unlock()
	o, err := s.scan(s.db.QueryRowContext(ctx, columns+"WHERE id=?", id))
	if err == nil && o.LogIssue == "" && o.Seq > 0 {
		sizes, e := s.measure(id, o.owners)
		if e != nil || sizes != o.sizes {
			o.LogIssue = "missing or damaged logs"
		}
	}
	return o, err
}

const pageBytes = 512 << 10

func pageLimit(n int) int {
	if n <= 0 || n > 256 {
		return 256
	}
	return n
}

// List returns newest first. Pass zero for the first page.
func (s *Store) List(ctx context.Context, before int64, limit int) ([]Operation, error) {
	rows, err := s.db.QueryContext(ctx, columns+"WHERE ?=0 OR id<? ORDER BY id DESC LIMIT ?", before, before, pageLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Operation{}
	size := 2
	for rows.Next() {
		o, err := s.scan(rows)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		size += len(raw) + 1
		if size > pageBytes {
			break
		}
		list = append(list, o)
	}
	return list, rows.Err()
}
