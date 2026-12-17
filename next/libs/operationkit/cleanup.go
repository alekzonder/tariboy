package operationkit

import (
	"context"
	"errors"
	"os"
	"time"
)

type CleanupResult struct {
	OverLimit bool  `json:"over_limit"`
	Bytes     int64 `json:"bytes"`
	Logs      int   `json:"logs"`
	History   int   `json:"history"`
}

func (s *Store) measure(id int64) ([2]int64, error) {
	var sizes [2]int64
	dir, err := s.directory(id, false)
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
		if err != nil || !info.Mode().IsRegular() {
			return sizes, errJournal
		}
		sizes[i] = info.Size()
	}
	return sizes, nil
}

type candidate struct {
	id, finished int64
	sizes        [2]int64
}

func (s *Store) candidates(ctx context.Context) ([]candidate, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,finished,events,output FROM operations ORDER BY finished,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.finished, &c.sizes[0], &c.sizes[1]); err != nil {
			return nil, err
		}
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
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
	for i, c := range candidates {
		if c.sizes == [2]int64{} {
			continue
		}
		sizes, err := s.measure(c.id)
		if err != nil {
			return result, err
		}
		for j, owned := range c.sizes {
			if owned == 0 {
				sizes[j] = 0
			}
		}
		candidates[i].sizes = sizes
		total += sizes[0] + sizes[1]
	}
	now := time.Now()
	for _, c := range candidates {
		if c.finished == 0 {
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
	return result, nil
}

func (s *Store) remove(ctx context.Context, c candidate, expire bool) error {
	dir, err := s.directory(c.id, false)
	if err == nil {
		defer dir.Close()
		for i, name := range files {
			if c.sizes[i] == 0 {
				continue
			}
			if err := dir.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if expire {
		_, err = s.db.ExecContext(ctx, "DELETE FROM operations WHERE id=? AND finished=?", c.id, c.finished)
	} else {
		_, err = s.db.ExecContext(ctx, "UPDATE operations SET events=0,output=0,issue='logs removed' WHERE id=? AND seq>0 AND finished=?", c.id, c.finished)
	}
	return err
}
