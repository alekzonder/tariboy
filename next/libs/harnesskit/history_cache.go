package harnesskit

import (
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"
)

// HistoryCache retains one immutable replay. Always read the head from the adapter.
type HistoryCache struct {
	mu       sync.Mutex
	key      string
	expires  time.Time
	timer    *time.Timer
	events   []Event
	prefixes [][sha256.Size]byte
}

const historyTTL = time.Minute

// Page replaces a previous replay even when the new one cannot be cached.
func (c *HistoryCache) Page(key string, events []Event, cursor string) (HistoryPage, error) {
	c.mu.Lock()
	if c.key == key {
		c.key, c.events, c.prefixes = "", nil, nil
		c.expires = time.Time{}
	}
	c.mu.Unlock()
	page, err := PageHistory(events, cursor)
	if err == nil && page.Next != "" {
		c.index(key, events)
	}
	return page, err
}

// Index replay prefixes once so each hit reads only one page.
func (c *HistoryCache) index(key string, events []Event) {
	const limit = 64 << 20
	h := sha256.New()
	var prefixes [][sha256.Size]byte
	size := 1
	for i := range events {
		data, err := json.Marshal(events[i])
		size += len(data) + 1
		if err != nil || size > limit {
			return
		}
		h.Write(data)
		h.Write([]byte{'\n'})
		var sum [sha256.Size]byte
		h.Sum(sum[:0])
		prefixes = append(prefixes, sum)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.events, c.prefixes = key, events, prefixes
	c.expires = time.Now().Add(historyTTL)
	if c.timer == nil {
		c.timer = time.AfterFunc(historyTTL, c.expire)
	} else {
		c.timer.Reset(historyTTL)
	}
}

func (c *HistoryCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !time.Now().Before(c.expires) {
		c.events = nil
		c.prefixes = nil
		c.key = ""
	}
}

// Get accepts a continuation for the same session and checked replay prefix.
func (c *HistoryCache) Get(key, cursor string) (HistoryPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cursor == "" || key != c.key || !time.Now().Before(c.expires) {
		return HistoryPage{}, false
	}
	page, err := replayPage(c.events, cursor, "replay", c.prefixes)
	if err != nil {
		return HistoryPage{}, false
	}
	c.expires = time.Now().Add(historyTTL)
	c.timer.Reset(historyTTL)
	return page, true
}
