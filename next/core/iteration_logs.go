package core

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/logindex"
)

const logLimit = 512 << 10

func logPath(stream string) string {
	if stream == "stdout" || stream == "stderr" {
		stream = "harness." + stream
	}
	return filepath.Join("logs", stream+".log")
}

func rawLog(dir, stream string) ([]byte, error) {
	switch stream {
	case "stdout", "stderr", "core", "shim":
	default:
		return nil, errors.New("unknown log stream")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, _, err := readLog(root, stream)
	return data, err
}

func readLog(root *os.Root, stream string) ([]byte, int64, error) {
	f, err := root.Open(logPath(stream))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	start := max(0, info.Size()-logLimit)
	data, err := io.ReadAll(io.NewSectionReader(f, start, logLimit))
	return data, start, err
}

type logStream struct {
	name       string
	data, line []byte
	offset     int64
	index      *logindex.Reader
	stamp      time.Time
	unknown    journal
}

// Roll the buffer in chunks so even a stream of empty lines uses bounded memory.
type journal []byte

func (j *journal) add(prefix string, line []byte) {
	*j = append(*j, prefix...)
	*j = append(*j, line...)
	*j = append(*j, '\n')
	if len(*j) > 2*logLimit {
		n := copy(*j, TrimJournal(*j, logLimit))
		*j = (*j)[:n]
	}
}

// TrimJournal keeps the source label on the first retained line, reusing data in place.
func TrimJournal(data []byte, limit int) []byte {
	if limit <= 0 {
		return nil
	}
	if len(data) <= limit {
		return data
	}
	cut := len(data) - limit
	start := bytes.LastIndexByte(data[:cut], '\n') + 1
	if start == cut {
		return data[cut:]
	}
	prefix, _, ok := bytes.Cut(data[start:], []byte("] "))
	end := bytes.IndexByte(data[cut:], '\n')
	if !ok || end < 0 {
		return nil
	}
	if end <= len(prefix)+2 {
		return data[cut+end+1:]
	}
	copy(data[cut:], data[start:start+len(prefix)+2])
	return data[cut:]
}

func (s *logStream) next() error {
	s.line = nil
	for len(s.data) > 0 {
		line, rest, newline := bytes.Cut(s.data, []byte("\n"))
		s.data = rest
		offset := s.offset
		s.offset += int64(len(line))
		if newline {
			s.offset++
			line = bytes.TrimSuffix(line, []byte("\r"))
		}
		s.stamp = time.Time{}
		if s.index != nil {
			var err error
			s.stamp, err = s.index.At(offset)
			if err != nil {
				return err
			}
		} else if s.name == "core" || s.name == "shim" {
			if prefix, msg, ok := bytes.Cut(line, []byte(" ")); ok && len(prefix) <= 35 {
				if stamp, err := time.Parse(time.RFC3339Nano, string(prefix)); err == nil {
					s.stamp = stamp.UTC()
					line = msg
				}
			}
		}
		if !s.stamp.IsZero() {
			s.line = line
			return nil
		}
		s.unknown.add("время неизвестно ["+s.name+"] ", line)
	}
	return nil
}

func combinedLogs(dir string, session bool) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	names := []string{"core", "shim", "stdout", "stderr"}
	if session {
		names = names[:2]
	}
	var streams []*logStream
	for _, name := range names {
		data, start, err := readLog(root, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := &logStream{name: name, data: data, offset: start}
		if name == "stdout" || name == "stderr" {
			file, err := root.Open(logPath(name) + ".idx")
			if err == nil {
				defer file.Close()
				s.index, err = logindex.Tail(file, int64(len(data)))
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if err := s.next(); err != nil {
			return nil, err
		}
		streams = append(streams, s)
	}
	return mergeLogs(streams)
}

func mergeLogs(streams []*logStream) ([]byte, error) {
	var out journal
	for {
		var first *logStream
		for _, s := range streams {
			if s.line != nil && (first == nil || s.stamp.Before(first.stamp)) {
				first = s
			}
		}
		if first == nil {
			break
		}
		out.add(first.stamp.Format(time.TimeOnly)+" ["+first.name+"] ", first.line)
		if err := first.next(); err != nil {
			return nil, err
		}
	}
	for _, s := range streams {
		out = append(out, TrimJournal(s.unknown, logLimit)...)
	}
	return TrimJournal(out, logLimit), nil
}
