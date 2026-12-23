package operationkit

import (
	"context"
	"errors"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/doug-martin/goqu/v9"
)

type CleanupResult struct {
	OverLimit bool  `json:"over_limit"`
	Bytes     int64 `json:"bytes"`
	Logs      int   `json:"logs"`
	History   int   `json:"history"`
}

func (s *Store) measure(id int64, owners [3]string) ([2]int64, error) {
	var sizes [2]int64
	dir, err := s.directory(id, &owners[0], false)
	if errors.Is(err, os.ErrNotExist) {
		return sizes, nil
	}
	if err != nil {
		return sizes, err
	}
	defer dir.Close()
	for i, name := range files {
		info, err := dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || identity(info) != owners[i+1] {
			return sizes, errJournal
		}
		sizes[i] = info.Size()
	}
	return sizes, nil
}

type candidate struct {
	id, finished int64
	sizes        [2]int64
	owners       [3]string
	skip         bool
}

func (s *Store) candidates(ctx context.Context) ([]candidate, error) {
	rows, err := s.q.From("operations").Select("id", "finished", "dir_id", "events_id", "output_id").
		Order(goqu.C("finished").Asc(), goqu.C("id").Asc()).Prepared(true).Executor().QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.finished, &c.owners[0], &c.owners[1], &c.owners[2]); err != nil {
			return nil, err
		}
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// CleanupNeeded coalesces completions after a cleanup found active logs over budget.
func (s *Store) CleanupNeeded() <-chan struct{} { return s.retry }

func (s *Store) completed() {
	s.files.Lock()
	defer s.files.Unlock()
	if s.overLimit {
		select {
		case s.retry <- struct{}{}:
		default:
		}
	}
}

func (s *Store) Cleanup(ctx context.Context, dryRun bool, olderThan time.Duration) (CleanupResult, error) {
	s.files.Lock()
	defer s.files.Unlock()
	var result CleanupResult
	if olderThan < 0 {
		return result, errors.New("invalid log age")
	}
	if olderThan == 0 {
		olderThan = s.policy.LogsAge
	}
	candidates, err := s.candidates(ctx)
	if err != nil {
		return result, err
	}
	var total int64
	var journalErr error
	for i, c := range candidates {
		if c.owners[0] == "" {
			continue
		}
		sizes, err := s.measure(c.id, c.owners)
		if err != nil {
			journalErr = errJournal
			candidates[i].skip = true
			continue
		}
		candidates[i].sizes = sizes
		total += sizes[0] + sizes[1]
	}
	now := time.Now()
	for _, c := range candidates {
		if c.skip || c.finished == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		age := now.Sub(time.Unix(0, c.finished))
		expire := age >= s.policy.HistoryAge
		if !expire && age < olderThan && total <= s.policy.MaxBytes {
			continue
		}
		size := c.sizes[0] + c.sizes[1]
		if !dryRun {
			if err := s.remove(ctx, c, expire); err != nil {
				if errors.Is(err, errJournal) {
					journalErr = errJournal
					continue
				}
				return result, err
			}
		}
		if size > 0 {
			result.Bytes += size
			result.Logs++
			total -= size
		}
		if expire {
			result.History++
		}
	}
	result.OverLimit = total > s.policy.MaxBytes
	if !dryRun {
		s.overLimit = result.OverLimit
	}
	return result, journalErr
}

func (s *Store) remove(ctx context.Context, c candidate, expire bool) error {
	var err error
	if c.owners[0] != "" {
		if err = s.removeFiles(c, expire); err != nil {
			return err
		}
	}
	match := goqu.Ex{"id": c.id, "finished": c.finished}
	if expire {
		_, err = s.q.Delete("operations").Where(match).Prepared(true).Executor().ExecContext(ctx)
	} else {
		_, err = s.q.Update("operations").Set(goqu.Record{
			"events": 0, "output": 0, "events_id": "", "output_id": "", "issue": "logs removed",
		}).Where(match, goqu.C("seq").Gt(0)).Prepared(true).Executor().ExecContext(ctx)
	}
	return err
}

func (s *Store) removeFiles(c candidate, expire bool) error {
	dir, err := s.directory(c.id, &c.owners[0], false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	for i, name := range files {
		if c.owners[i+1] == "" {
			continue
		}
		info, err := dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || identity(info) != c.owners[i+1] {
			return errJournal
		}
		if err := dir.Remove(name); err != nil {
			return err
		}
	}
	if expire {
		name := strconv.FormatInt(c.id, 10)
		info, err := s.root.Lstat(name)
		if err != nil || !info.IsDir() || identity(info) != c.owners[0] {
			return errJournal
		}
		if err = s.root.Remove(name); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return nil
}
