package operationkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type Event struct {
	Seq         int64         `json:"seq"`
	Time        time.Time     `json:"time"`
	OperationID int64         `json:"operation_id"`
	RequestID   string        `json:"request_id,omitempty"`
	Level       string        `json:"level"`
	Stage       string        `json:"stage,omitempty"`
	Component   string        `json:"component,omitempty"`
	Message     string        `json:"message"`
	Code        string        `json:"code,omitempty"`
	Current     int64         `json:"current,omitempty"`
	Total       int64         `json:"total,omitempty"`
	Duration    time.Duration `json:"duration,omitempty"`
}

type Reporter struct {
	mu        sync.Mutex
	id        int64
	manager   *Manager
	project   func(Event) Event
	done      bool
	seq       int64
	sizes     [2]int64
	requestID string
}

func (r *Reporter) ID() int64 { return r.id }

var files = [2]string{"events.jsonl", "output.log"}
var errJournal = errors.New("operation logs unavailable or damaged")

func (r *Reporter) Report(e Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return ErrClosed
	}
	if r.project == nil {
		return errors.New("operation requires a log projector")
	}
	e = r.project(e)
	e.Time, e.OperationID, e.RequestID, e.Seq = time.Now().UTC(), r.id, r.requestID, r.seq+1
	line, err := json.Marshal(e)
	if err != nil || len(line) > 32<<10 {
		return errors.New("invalid or oversized event")
	}
	r.seq++
	m := r.manager
	s := m.store
	s.files.Lock()
	issue := ""
	if err = r.append(e, append(line, '\n')); err != nil {
		issue = "incomplete logs"
	}
	_, saveErr := s.db.Exec(`UPDATE operations SET seq=?,stage=coalesce(nullif(?,''),stage),events=?,output=?,issue=coalesce(nullif(?,''),issue) WHERE id=? AND status='running'`, r.seq, e.Stage, r.sizes[0], r.sizes[1], issue, r.id)
	s.files.Unlock()
	m.mu.Lock()
	m.changed()
	m.mu.Unlock()
	return errors.Join(err, saveErr)
}

// Pin the directory and verify identity before touching any child, even for in-tree symlinks.
func (s *Store) directory(id int64, create bool) (*os.Root, error) {
	name := strconv.FormatInt(id, 10)
	if create {
		if err := s.root.Mkdir(name, 0700); err != nil {
			return nil, errJournal
		}
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errJournal
	}
	dir, err := s.root.OpenRoot(name)
	if err != nil {
		return nil, errJournal
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, errJournal
	}
	return dir, nil
}

func journalFile(dir *os.Root, name string, flags int) (*os.File, error) {
	if flags&os.O_CREATE == 0 {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errJournal
		}
	}
	f, err := dir.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, errJournal
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		f.Close()
		return nil, errJournal
	}
	return f, nil
}

func (r *Reporter) append(e Event, line []byte) error {
	s := r.manager.store
	dir, err := s.directory(r.id, r.sizes[0] == 0)
	if err != nil {
		return errJournal
	}
	defer dir.Close()
	for i, name := range files {
		if i == 1 && e.Level != "DEBUG" {
			break
		}
		flags := os.O_RDWR | os.O_APPEND
		if r.sizes[i] == 0 {
			flags |= os.O_CREATE | os.O_EXCL
		}
		f, err := journalFile(dir, name, flags)
		if err != nil {
			return err
		}
		size, writeErr := appendLine(f, line, e, s.policy.OperationBytes/2, r.sizes[i])
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			if r.sizes[i] == 0 {
				r.sizes[i] = -1
			}
			return errJournal
		}
		r.sizes[i] = size
	}
	return nil
}

func gap(id, seq int64) Event {
	return Event{OperationID: id, Seq: seq, Code: "gap", Level: "WARN", Message: "Records omitted"}
}

// Trim in batches so most writes remain appends. Keep complete lines at both ends.
func appendLine(f *os.File, line []byte, e Event, limit, expected int64) (int64, error) {
	info, err := f.Stat()
	if err != nil || info.Size() != expected || int64(len(line)) > limit {
		return 0, errJournal
	}
	if expected+int64(len(line)) > limit {
		data, err := io.ReadAll(io.LimitReader(f, limit))
		if err != nil {
			return 0, err
		}
		if len(data) == 0 || data[len(data)-1] != '\n' {
			return 0, errJournal
		}
		head := data[:bytes.LastIndexByte(data[:len(data)/4], '\n')+1]
		tail := data[3*len(data)/4:]
		tail = tail[bytes.IndexByte(tail, '\n')+1:]
		seq := e.Seq
		if len(tail) > 0 {
			var first Event
			if err = json.Unmarshal(tail[:bytes.IndexByte(tail, '\n')], &first); err != nil {
				return 0, err
			}
			seq = first.Seq
		}
		marker, _ := json.Marshal(gap(e.OperationID, seq-1))
		data = bytes.Join([][]byte{head, marker, {'\n'}, tail, line}, nil)
		if int64(len(data)) > limit {
			return 0, errJournal
		}
		if err = f.Truncate(0); err != nil {
			return 0, err
		}
		line, expected = data, 0
	}
	n, err := f.Write(line)
	return expected + int64(n), err
}

func (s *Store) Logs(ctx context.Context, id, after int64, limit int) ([]Event, error) {
	s.files.Lock()
	defer s.files.Unlock()
	o, err := scan(s.db.QueryRowContext(ctx, columns+"WHERE id=?", id))
	if err != nil {
		return nil, err
	}
	if o.Seq == 0 || after >= o.Seq {
		return []Event{}, nil
	}
	dir, err := s.directory(id, false)
	if err != nil {
		return []Event{gap(id, o.Seq)}, nil
	}
	defer dir.Close()
	f, err := journalFile(dir, files[0], os.O_RDONLY)
	if err != nil {
		return []Event{gap(id, o.Seq)}, nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, o.sizes[0]))
	events := []Event{}
	size := 256
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var e Event
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e.OperationID != id || e.Seq > o.Seq {
			break
		}
		if e.Seq <= after {
			continue
		}
		encoded, _ := json.Marshal(e)
		size += len(encoded) + 1
		if size > pageBytes {
			return events, nil
		}
		events = append(events, e)
		after = e.Seq
		if len(events) >= pageLimit(limit) {
			return events, nil
		}
	}
	if after < o.Seq {
		_, err = s.db.ExecContext(ctx, "UPDATE operations SET issue='damaged logs' WHERE id=? AND issue=''", id)
		if err != nil {
			return events, err
		}
		events = append(events, gap(id, o.Seq))
	}
	return events, scanner.Err()
}
