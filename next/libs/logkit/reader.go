package logkit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Filter struct {
	Level       slog.Level
	RequestID   string
	OperationID int64
	Component   string
	Since       time.Time
	Tail        int
	Follow      bool
}

func (f Filter) match(r Record) bool {
	return r.Level >= f.Level && !r.Time.Before(f.Since) &&
		(f.Component == "" || f.Component == r.Component) &&
		(f.RequestID == "" || f.RequestID == r.RequestID) &&
		(f.OperationID == 0 || f.OperationID == r.OperationID)
}

type stream struct {
	file      *os.File
	input     *bufio.Reader
	partial   []byte
	oversized bool
}

func (s *stream) drain(ctx context.Context, f Filter, emit func(Record) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		part, err := s.input.ReadSlice('\n')
		if err == bufio.ErrBufferFull || len(s.partial)+len(part) > s.input.Size() {
			s.oversized = true
		}
		if !s.oversized {
			s.partial = append(s.partial, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var r Record
		valid := !s.oversized && json.Unmarshal(s.partial, &r) == nil && !r.Time.IsZero() && r.Message != ""
		s.partial = s.partial[:0]
		s.oversized = false
		if valid {
			r.sanitize()
			if f.match(r) {
				if err := emit(r); err != nil {
					return err
				}
			}
		}
	}
}

// resume locates the last open file in the rotated set before advancing.
func (s *stream) resume(dir *os.Root, name string) (*os.File, error) {
	lock, err := lockDirectory(dir, syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, errRotated
	}
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	// A crash can leave only archives between rename and creation.
	current, currentErr := dir.Lstat(name)
	if currentErr == nil {
		if err = validate(current); err != nil {
			return nil, err
		}
	} else if !errors.Is(currentErr, os.ErrNotExist) {
		return nil, currentErr
	}
	var previous os.FileInfo
	if s.file != nil {
		previous, err = s.file.Stat()
		if err != nil {
			return nil, err
		}
		if current != nil && os.SameFile(current, previous) {
			return nil, nil
		}
	}
	list, err := indices(dir, name)
	if err != nil {
		return nil, err
	}
	next := current
	for _, i := range list {
		info, err := dir.Lstat(archive(name, i))
		if err != nil {
			return nil, err
		}
		if err = validate(info); err != nil {
			return nil, err
		}
		if os.SameFile(info, previous) {
			next = current
			continue
		}
		if next == current {
			next = info
		}
	}
	if next == nil {
		if previous == nil {
			return nil, currentErr
		}
		return nil, nil
	}
	return openFile(dir, next.Name(), os.O_RDONLY, next)
}

func (s *stream) poll(ctx context.Context, dir *os.Root, name string, f Filter, emit func(Record) error) error {
	for {
		if s.file != nil {
			if err := s.drain(ctx, f, emit); err != nil {
				return err
			}
		}
		// The callback may have overlapped rotation. Locate the next file afresh.
		file, err := s.resume(dir, name)
		if errors.Is(err, errRotated) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Millisecond):
				continue
			}
		}
		if err == nil && file == nil {
			return nil
		}
		if f.Follow && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if s.file != nil {
			// A writer may have appended between the first EOF and rotation.
			if err = s.drain(ctx, f, emit); err != nil {
				file.Close()
				return err
			}
			s.file.Close()
		}
		*s = stream{file: file, input: bufio.NewReaderSize(file, 16384)}
	}
}

func Read(ctx context.Context, path string, f Filter, emit func(Record) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.Tail < 0 || f.Tail > 10000 {
		return errors.New("invalid log tail")
	}
	dir, err := directory(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	var s stream
	defer func() {
		if s.file != nil {
			s.file.Close()
		}
	}()
	name := filepath.Base(path)
	var tail []Record
	pos := 0
	collect := emit
	if f.Tail > 0 {
		collect = func(r Record) error {
			if len(tail) < f.Tail {
				tail = append(tail, r)
			} else {
				tail[pos] = r
				pos = (pos + 1) % f.Tail
			}
			return nil
		}
	}
	if err = s.poll(ctx, dir, name, f, collect); err != nil {
		return err
	}
	for i := range tail {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = emit(tail[(pos+i)%len(tail)]); err != nil {
			return err
		}
	}
	if !f.Follow {
		return nil
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			err = s.poll(ctx, dir, name, f, emit)
			if err != nil {
				return err
			}
		}
	}
}
