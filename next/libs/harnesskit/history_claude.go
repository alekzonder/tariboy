package harnesskit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"syscall"
)

// reverseLog reads each block once, retaining at most one partial JSONL record.
type reverseLog struct {
	f   *os.File
	end int64
	buf []byte
}

func (r *reverseLog) line() ([]byte, error) {
	for {
		if i := bytes.LastIndexByte(r.buf, '\n'); i >= 0 {
			line := r.buf[i+1:]
			r.buf = r.buf[:i]
			return line, nil
		}
		if r.end == 0 {
			line := r.buf
			r.buf = nil
			return line, nil
		}
		n := min(r.end, max(64<<10, int64(len(r.buf))))
		r.end -= n
		buf := make([]byte, int(n)+len(r.buf))
		if _, err := r.f.ReadAt(buf[:n], r.end); err != nil {
			return nil, ErrClosed
		}
		copy(buf[n:], r.buf)
		r.buf = buf
		if len(r.buf) >= maxFrame && bytes.LastIndexByte(r.buf, '\n') < 0 {
			return nil, ErrClosed
		}
	}
}

func claudePage(ctx context.Context, dir, id, cursor string) (HistoryPage, *string, error) {
	if dir == "" {
		return HistoryPage{}, nil, ErrUnsupported
	}
	f, err := os.OpenInRoot(dir, id+".jsonl")
	if err != nil {
		return HistoryPage{}, nil, ErrClosed
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return HistoryPage{}, nil, ErrClosed
	}
	stat := info.Sys().(*syscall.Stat_t)
	source := fmt.Sprintf("%s:%d:%d", id, stat.Dev, stat.Ino)
	p, err := position(cursor, "claude:"+digest([]byte(source)))
	if err != nil || p.Native != "" || cursor != "" && p.Offset == 0 || p.Offset > info.Size() {
		return HistoryPage{}, nil, ErrInvalid
	}
	end := info.Size()
	if cursor != "" {
		end = p.Offset
	}
	r := reverseLog{f: f, end: end}
	return r.page(ctx, id, p)
}

func (r *reverseLog) page(ctx context.Context, id string, p historyPosition) (HistoryPage, *string, error) {
	tail := r.end
	end := tail
	var b historyBuilder
	var title, generated *string
	for end > 0 {
		if err := ctx.Err(); err != nil {
			return HistoryPage{}, nil, err
		}
		line, err := r.line()
		if err != nil {
			return HistoryPage{}, nil, err
		}
		boundary := end
		end = r.end + int64(len(r.buf))
		if len(line) == 0 && boundary == tail && p.Offset == 0 {
			continue
		}
		if p.Before > 0 && digest(line) != p.Digest {
			return HistoryPage{}, nil, ErrInvalid
		}
		var row object
		if len(line) >= maxFrame || !decodeLine(line, &row) {
			return HistoryPage{}, nil, ErrClosed
		}
		if row["sessionId"] != id {
			continue
		}
		if p.Offset == 0 {
			switch row["type"] {
			case "custom-title":
				if title == nil {
					title = nativeTitle(row, "customTitle")
				}
			case "ai-title":
				if generated == nil {
					generated = nativeTitle(row, "aiTitle")
				}
			}
		}
		events := claudeEvents(row)
		if p.Before > len(events) {
			return HistoryPage{}, nil, ErrInvalid
		}
		if p.Before > 0 {
			events = events[:p.Before]
			p.Before = 0
		}
		for i := range events {
			events[i].SessionID = id
		}
		n, err := b.add(events)
		if err != nil {
			return HistoryPage{}, nil, err
		}
		if n > 0 {
			p.Before = n
			p.Offset = boundary
			p.Digest = digest(line)
			break
		}
	}
	page, err := b.finish(p)
	if title == nil && page.Next == "" {
		title = generated
	}
	return page, title, err
}
