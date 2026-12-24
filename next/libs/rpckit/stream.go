package rpckit

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

type Stream struct {
	Mode        string          `json:"mode"`
	EventSchema json.RawMessage `json:"eventSchema"`
}

func ValidStreamMode(mode string) bool {
	return mode == "live" || mode == "buffered" || mode == "persistent"
}

type Cursor struct {
	Generation string `json:"generation,omitempty"`
	After      uint64 `json:"after,omitempty"`
}

// Source reads the next page from the owner's log. A live source must
// report its current head on the first read with an empty cursor.
type Source[E any] func(context.Context, Cursor) (Page[E], error)

type Page[E any] struct {
	Generation string `json:"generation"`
	Seq        uint64 `json:"seq"`
	Gap        bool   `json:"gap"`
	Events     []E    `json:"events"`
	Complete   bool   `json:"complete,omitempty"`
}

type Batch[E any] struct {
	SubscriptionID string `json:"subscription_id"`
	Page[E]
}

// Buffer retains at most capacity immutable events for one generation.
type Buffer[E any] struct {
	mu         sync.Mutex
	generation string
	seq        uint64
	events     []E
	limit      int
	changed    chan struct{}
}

func NewBuffer[E any](generation string, capacity int) *Buffer[E] {
	if capacity < 1 {
		panic("positive stream capacity required")
	}
	return &Buffer[E]{generation: generation, limit: capacity, changed: make(chan struct{})}
}

func (b *Buffer[E]) Publish(e E) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	close(b.changed)
	b.changed = make(chan struct{})
	if len(b.events) == b.limit {
		var zero E
		b.events[0] = zero
		b.events = b.events[1:]
	}
	b.events = append(b.events, e)
	return b.seq
}

func (b *Buffer[E]) Read(ctx context.Context, c Cursor) (Page[E], error) {
	b.mu.Lock()
	if c.Generation != "" && c.Generation == b.generation && c.After == b.seq {
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return Page[E]{}, ctx.Err()
		case <-time.After(15 * time.Second):
		}
		b.mu.Lock()
	}
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Page[E]{}, err
	}
	first := b.seq - uint64(len(b.events))
	gap := c.Generation != "" && c.Generation != b.generation || c.After < first || c.After > b.seq
	if gap {
		c.After = first
	}
	return Page[E]{Generation: b.generation, Seq: b.seq, Gap: gap, Events: slices.Clone(b.events[c.After-first:])}, nil
}

// DeclareStream attaches event metadata to an existing method. Its ordinary
// call and stream reader are separate handlers.
func DeclareStream[E any](r *Registry, method, mode string) error {
	schema, err := Schema[E]()
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.methods[method]
	if !ok || !ValidStreamMode(mode) || entry.Stream != nil {
		return errors.New("invalid stream declaration")
	}
	entry.Stream = &Stream{Mode: mode, EventSchema: schema}
	r.methods[method] = entry
	return nil
}
