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

const maxNativeTitleRunes = 160

func nativeTitle(m object, key string) *string {
	value, found := m[key]
	text, ok := value.(string)
	if !found || (!ok && value != nil) {
		return nil
	}
	var b strings.Builder
	n := 0
	for _, r := range text {
		if n >= maxNativeTitleRunes {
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

func acpTitle(m object) *string {
	// OpenCode lists a timestamp placeholder while generating the title.
	if stamp, ok := strings.CutPrefix(str(m, "title"), "New session - "); ok {
		if _, err := time.Parse(time.RFC3339, stamp); err == nil {
			return nil
		}
	}
	return nativeTitle(m, "title")
}

// Refresh through the existing process without delaying the next turn.
func (s *Session) refreshTitleLocked() {
	if s.iteration || !s.codex && (!s.listTitles || s.title != nil) {
		return
	}
	if s.titleRead != nil {
		s.titleRead()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.titleRead = cancel
	go func(previous *string) {
		defer cancel()
		s.lookupTitle(ctx, previous)
		if s.codex {
			return
		}
		for _, delay := range []time.Duration{500 * time.Millisecond, 2 * time.Second, 5 * time.Second} {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-time.After(delay):
			}
			if s.SessionTitle() != nil {
				return
			}
			s.lookupTitle(ctx, previous)
		}
	}(s.title)
}

// Every notification replaces the pointer, even when it clears the name.
func (s *Session) lookupTitle(ctx context.Context, previous *string) {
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
	pages:
		for {
			r, err := s.call(ctx, "session/list", p)
			if err != nil {
				return
			}
			for _, row := range list(r, "sessions") {
				if str(row, "sessionId") == s.id {
					title = acpTitle(row)
					break pages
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
	if ctx.Err() == nil && title != nil && s.title == previous {
		s.title = title
	}
}
