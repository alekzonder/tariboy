package harnesskit

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
)

var ErrHistoryEventTooLarge = errors.New("history event exceeds the page size limit")

type HistoryPage struct {
	Events []Event `json:"events"`
	Next   string  `json:"next,omitempty"`
}

const maxHistoryCursor = 8192

type historyPosition struct {
	Source string
	Native string
	Offset int64
	Before int
	Digest string
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (p historyPosition) encode() string {
	data, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(data)
}

func position(cursor, source string) (historyPosition, error) {
	p := historyPosition{Source: "1:" + source}
	if cursor == "" {
		return p, nil
	}
	if len(cursor) > maxHistoryCursor {
		return p, ErrInvalid
	}
	var got historyPosition
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(data, &got) != nil || got.Source != p.Source || got.encode() != cursor {
		return p, ErrInvalid
	}
	if got.Before < 0 || got.Offset < 0 || got.Before == 0 && got.Native == "" {
		return p, ErrInvalid
	}
	if len(got.Digest) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return p, ErrInvalid
	}
	return got, nil
}

type historyBuilder struct {
	events []Event
	size   int
}

// add consumes a chronological batch backwards and returns the unconsumed count.
func (b *historyBuilder) add(events []Event) (int, error) {
	for i, e := range slices.Backward(events) {
		if len(b.events) == 50 {
			return i + 1, nil
		}
		data, err := json.Marshal(e)
		if err != nil {
			return 0, err
		}
		if b.size+len(data)+1 > (1<<20)-(16<<10) {
			if len(b.events) == 0 {
				return 0, ErrHistoryEventTooLarge
			}
			return i + 1, nil
		}
		b.events = append(b.events, e)
		b.size += len(data) + 1
	}
	return 0, nil
}

func (b *historyBuilder) finish(p historyPosition) (HistoryPage, error) {
	page := HistoryPage{Events: b.events}
	if p.Before > 0 || p.Native != "" {
		page.Next = p.encode()
		if len(page.Next) > maxHistoryCursor {
			return HistoryPage{}, ErrInvalid
		}
	}
	slices.Reverse(page.Events)
	return page, nil
}

func eventDigest(events []Event) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for i := range events {
		_ = enc.Encode(events[i])
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// PageHistory pages a chronological replay. Appends leave the older prefix intact.
func PageHistory(events []Event, cursor string) (HistoryPage, error) {
	return replayPage(events, cursor, "replay", nil)
}

func replayPage(events []Event, cursor, source string, prefixes [][sha256.Size]byte) (HistoryPage, error) {
	prefix := func(n int) string {
		if prefixes != nil {
			return base64.RawURLEncoding.EncodeToString(prefixes[n-1][:])
		}
		return eventDigest(events[:n])
	}
	p, err := position(cursor, source)
	if err != nil || p.Native != "" || p.Offset != 0 || p.Before > len(events) {
		return HistoryPage{}, ErrInvalid
	}
	if cursor != "" {
		events = events[:p.Before]
		if prefix(p.Before) != p.Digest {
			return HistoryPage{}, ErrInvalid
		}
	}
	var b historyBuilder
	p.Before, err = b.add(events)
	if err != nil {
		return HistoryPage{}, err
	}
	if p.Before > 0 {
		p.Digest = prefix(p.Before)
	}
	return b.finish(p)
}

// HistoryPage reads the newest events or resumes at an older boundary.
func (s *Session) HistoryPage(ctx context.Context, cursor string) (HistoryPage, error) {
	if !s.ready() {
		return HistoryPage{}, ErrClosed
	}
	if s.codex {
		page, err := s.codexPage(ctx, cursor)
		if err == nil && cursor == "" {
			s.mu.Lock()
			s.refreshTitleLocked()
			s.mu.Unlock()
		}
		return page, err
	}
	if s.caps.History != Supported {
		return HistoryPage{}, ErrUnsupported
	}
	if s.claude != nil {
		page, title, err := claudePage(ctx, s.claude.dir, s.id, cursor)
		if err == nil && title != nil && cursor == "" {
			s.mu.Lock()
			s.title = title
			s.mu.Unlock()
		}
		return page, err
	}
	replay, err := s.history(ctx)
	if err != nil {
		return HistoryPage{}, err
	}
	return PageHistory(replay, cursor)
}

// ReadHistoryPage reads an offline session without submitting a prompt.
func (c Config) ReadHistoryPage(ctx context.Context, cursor string) (HistoryPage, *string, error) {
	c.MCP = nil
	c.DisabledNativeMCP = nil
	c.Skills = SkillLaunchConfig{}
	if c.SessionID == "" || len(cursor) > maxHistoryCursor {
		return HistoryPage{}, nil, ErrInvalid
	}
	if c.Harness == "claude" {
		if err := c.Validate(ctx); err != nil {
			return HistoryPage{}, nil, err
		}
		return claudePage(ctx, claudeDir(c), c.SessionID, cursor)
	}
	s, err := c.historySession(ctx)
	if err != nil {
		return HistoryPage{}, nil, err
	}
	defer s.Close()
	var page HistoryPage
	if s.codex {
		page, err = s.codexPage(ctx, cursor)
	} else {
		page, err = s.HistoryPage(ctx, cursor)
	}
	if err == nil && cursor == "" && (s.codex || s.listTitles) && s.SessionTitle() == nil {
		s.lookupTitle(ctx, nil)
	}
	return page, s.SessionTitle(), err
}
