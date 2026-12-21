package harnesskit

import (
	"context"
	"strings"
	"time"
	"unicode"
)

// SessionTitle distinguishes a missing update from a cleared title.
func (s *Session) SessionTitle() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title == nil {
		return nil
	}
	title := *s.title
	return &title
}

func nativeTitle(m object, key string) *string {
	value, found := m[key]
	text, ok := value.(string)
	if !found || (!ok && value != nil) {
		return nil
	}
	var b strings.Builder
	n := 0
	for _, r := range text {
		if n >= 160 {
			break
		}
		if !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	title := strings.Join(strings.Fields(b.String()), " ")
	return &title
}

// Only read titles from the matching session. A newer notification wins.
func (s *Session) lookupTitle(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var title *string
	if s.codex {
		r, err := s.call(ctx, "thread/read", object{"threadId": s.id, "includeTurns": false})
		thread := child(r, "thread")
		if err == nil && str(thread, "id") == s.id {
			title = nativeTitle(thread, "name")
		}
	} else {
		p := object{"cwd": s.cwd}
		for title == nil {
			r, err := s.call(ctx, "session/list", p)
			if err != nil {
				return
			}
			for _, row := range list(r, "sessions") {
				if str(row, "sessionId") == s.id {
					title = nativeTitle(row, "title")
					break
				}
			}
			next := str(r, "nextCursor")
			if next == "" || next == p["cursor"] {
				break
			}
			p["cursor"] = next
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title == nil {
		s.title = title
	}
}
