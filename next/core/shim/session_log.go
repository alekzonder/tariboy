package shim

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

// The reader only copies references under this lock. Encoding and socket
// writes happen after release so a slow observer cannot stall generation.
type sessionLog struct {
	mu      sync.Mutex
	entries []sessionEntry
	size    int
	seq     uint64
	outcome string
	last    time.Time
}
type sessionEntry struct {
	event harnesskit.Event
	size  int
}

func (l *sessionLog) touch() { l.mu.Lock(); l.last = time.Now(); l.mu.Unlock() }
func (l *sessionLog) expired(seq uint64, d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return seq == l.seq && time.Since(l.last) >= d
}
func (l *sessionLog) add(e harnesskit.Event) {
	b, _ := json.Marshal(e)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq = e.Seq
	l.last = time.Now()
	if e.Kind == "done" || e.Kind == "error" {
		l.outcome = e.Status
	}
	l.size += len(b)
	l.entries = append(l.entries, sessionEntry{e, len(b)})
	for l.size > 512<<10 {
		l.size -= l.entries[0].size
		l.entries[0] = sessionEntry{}
		l.entries = l.entries[1:]
	}
}
func (l *sessionLog) read(q SessionRequest, r *SessionReply) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r.Outcome = l.outcome
	if q.Method != "watch" {
		return
	}
	after := q.After
	for _, entry := range l.entries {
		e := entry.event
		if e.Seq <= after {
			continue
		}
		if e.Seq != after+1 {
			r.Gap = true
		}
		r.Events = append(r.Events, e)
		after = e.Seq
	}
	r.Gap = r.Gap || after != l.seq
	r.Seq = l.seq
}
