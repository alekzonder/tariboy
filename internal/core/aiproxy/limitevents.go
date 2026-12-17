package aiproxy

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LimitEventWindow is how long after an ai.limit.exhausted event of a limit
// and a value the refusals of that value write no other.
const LimitEventWindow = 10 * time.Second

// LimitEventWriteTimeout bounds one write of an event, the wait for the
// write connection included: a write behind a long write transaction gives
// up and is forgotten, so the daemon's stop never waits for it longer.
const LimitEventWriteTimeout = 10 * time.Second

// limitLabel is the lease label the proxy checks the limits of.
const limitLabel = bundled.BudgetLabel

// LimitEventsConfig configures LimitEvents.
type LimitEventsConfig struct {
	// DB is the daemon's database; each event is written in its own
	// transaction.
	DB *sql.DB
	// Notify wakes the readers of the event log after a write; nil wakes
	// none.
	Notify func()
	// Clock is the time of the throttle and of the event; nil is time.Now.
	Clock func() time.Time
	// Window is the throttle window; 0 is LimitEventWindow.
	Window time.Duration
	// WriteTimeout bounds one write; 0 is LimitEventWriteTimeout. A write
	// that times out is a failed write.
	WriteTimeout time.Duration
	// Log gets the failed writes; nil is slog.Default().
	Log *slog.Logger
}

// limitEventKey is what the throttle counts events of.
type limitEventKey struct{ module, limit, value string }

// LimitEvents writes the ai.limit.exhausted events of the proxy's refusals:
// at most one for each module, limit and value in a window, kept in memory
// and empty after a restart. Exhausted returns at once; the write runs in a
// goroutine, off the request path. A failed write is logged and forgotten,
// so the next refusal writes it.
type LimitEvents struct {
	cfg    LimitEventsConfig
	mu     sync.Mutex
	sent   map[limitEventKey]time.Time // the time of a write that succeeded or runs
	closed bool
	wg     sync.WaitGroup
}

// NewLimitEvents returns the writer.
func NewLimitEvents(cfg LimitEventsConfig) *LimitEvents {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Window <= 0 {
		cfg.Window = LimitEventWindow
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = LimitEventWriteTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &LimitEvents{cfg: cfg, sent: map[limitEventKey]time.Time{}}
}

// Exhausted is the proxy's LimitExhausted: it writes the event of a refusal
// of agent's request with value under hit, unless one was written for the
// same limit and value within the window, or the writer is closed.
func (w *LimitEvents) Exhausted(agent, value string, hit ailimits.Hit) {
	key := limitEventKey{hit.Module, hit.ID, value}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	now := w.cfg.Clock()
	if at, ok := w.sent[key]; ok && now.Sub(at) < w.cfg.Window {
		return
	}
	for k, at := range w.sent {
		if now.Sub(at) >= w.cfg.Window {
			delete(w.sent, k)
		}
	}
	w.sent[key] = now
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		if err := w.write(agent, value, hit, now); err != nil {
			w.cfg.Log.Warn("ai limit exhausted: event not written", "module", hit.Module, "limit", hit.ID,
				"value", value, "err", err)
			w.forget(key, now)
			return
		}
		if w.cfg.Notify != nil {
			w.cfg.Notify()
		}
	}()
}

// forget drops the throttle entry a failed write made, unless a later write
// has replaced it.
func (w *LimitEvents) forget(key limitEventKey, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sent[key].Equal(at) {
		delete(w.sent, key)
	}
}

func (w *LimitEvents) write(agent, value string, hit ailimits.Hit, at time.Time) error {
	data, err := eventData(modproto.AILimitExhausted{Module: hit.Module, Limit: hit.ID, Label: limitLabel,
		Value: value, LimitUSD: hit.LimitUSD, SpentUSD: hit.SpentUSD})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.cfg.WriteTimeout)
	defer cancel()
	tx, err := w.cfg.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := modevents.AppendTx(tx, modproto.EventAILimitExhausted, agent, data, at); err != nil {
		return err
	}
	return tx.Commit()
}

// eventData is v as the JSON object of an event's data, with v's field names.
func eventData(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	return data, json.Unmarshal(raw, &data)
}

// Wait waits for the writes in flight.
func (w *LimitEvents) Wait() { w.wg.Wait() }

// Close makes every later refusal write nothing and waits for the writes in
// flight. The daemon calls it after the proxy stopped and before the store
// closes.
func (w *LimitEvents) Close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.wg.Wait()
}
