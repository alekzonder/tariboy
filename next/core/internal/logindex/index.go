// Package logindex records receipt times without modifying process output.
package logindex

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"
	"time"
)

// Each complete record stores the exclusive byte offset and UTC Unix nanoseconds.
const recordSize = 16

type Writer struct {
	raw, index *os.File
	end        int64
}

func Create(path string) (*Writer, error) {
	raw, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	index, err := os.OpenFile(path+".idx", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return &Writer{raw: raw, index: index}, nil
}

func (w *Writer) Close() {
	w.raw.Close()
	if w.index != nil {
		w.index.Close()
	}
}

func (w *Writer) Write(p []byte) (int, error) {
	now := time.Now().UnixNano()
	n, err := w.raw.Write(p)
	if n > 0 && w.index != nil {
		w.end += int64(n)
		var b [recordSize]byte
		binary.LittleEndian.PutUint64(b[:], uint64(w.end))
		binary.LittleEndian.PutUint64(b[8:], uint64(now))
		// Never attribute unindexed bytes to a later write or interrupt raw output.
		if _, e := w.index.Write(b[:]); e != nil {
			w.index.Close()
			w.index = nil
		}
	}
	return n, err
}

type Reader struct {
	records *bufio.Reader
	end     int64
	stamp   time.Time
}

// Tail needs at most one record per retained byte. Ignore an in-flight record.
func Tail(file *os.File, size int64) (*Reader, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read", Path: file.Name(), Err: os.ErrInvalid}
	}
	end := info.Size() / recordSize * recordSize
	start := max(0, end-size*recordSize)
	r := &Reader{records: bufio.NewReader(io.NewSectionReader(file, start, end-start))}
	// If the index grew since the raw read, earlier bytes have no record in this window.
	if start > 0 {
		var previous [8]byte
		if _, err := file.ReadAt(previous[:], start-recordSize); err != nil {
			return nil, err
		}
		r.end = int64(binary.LittleEndian.Uint64(previous[:]))
	}
	return r, nil
}

// At looks up increasing offsets. An unindexed suffix has unknown time.
func (r *Reader) At(offset int64) (time.Time, error) {
	for offset >= r.end {
		b, err := r.records.Peek(recordSize)
		if err == io.EOF {
			return time.Time{}, nil
		}
		if err != nil {
			return time.Time{}, err
		}
		r.end = int64(binary.LittleEndian.Uint64(b))
		r.stamp = time.Unix(0, int64(binary.LittleEndian.Uint64(b[8:]))).UTC()
		r.records.Discard(recordSize)
	}
	return r.stamp, nil
}
