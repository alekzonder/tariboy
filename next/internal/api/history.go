package api

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/google/uuid"
)

type historyPageRequest struct {
	ID     string `json:"id"`
	RunID  string `json:"run_id,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type historyPage struct {
	Events []harnesskit.Event `json:"events"`
	Next   string             `json:"next,omitempty"`
}

// Split a single native read so changes to a live turn cannot shift subsequent pages.
func splitHistory(events []harnesskit.Event) ([][]harnesskit.Event, error) {
	const budget = rpckit.MaxMessageSize - 4096
	var pages [][]harnesskit.Event
	start, size := 0, 0
	for i, event := range events {
		data, err := json.Marshal(event)
		if err != nil {
			return nil, err
		}
		n := len(data) + 1
		if n > budget {
			return nil, &rpckit.Error{Code: -32000, Message: "A history event exceeds the RPC size limit."}
		}
		if size+n > budget {
			pages = append(pages, events[start:i:i])
			start, size = i, 0
		}
		size += n
	}
	return append(pages, events[start:]), nil
}

type historyReader func(context.Context, string, string) ([]harnesskit.Event, error)

func historyPages(read historyReader) func(context.Context, historyPageRequest) (historyPage, error) {
	type pending struct {
		owner   OperatorIdentity
		id, run string
		pages   [][]harnesskit.Event
		timer   *time.Timer
	}
	var mu sync.Mutex
	cursors := make(map[string]pending)
	retained := 0
	drop := func(key string) {
		retained -= len(cursors[key].pages)
		delete(cursors, key)
	}
	return func(ctx context.Context, p historyPageRequest) (historyPage, error) {
		owner, _ := ctx.Value(identityKey{}).(OperatorIdentity)
		var pages [][]harnesskit.Event
		if p.Cursor == "" {
			events, err := read(ctx, p.ID, p.RunID)
			if err != nil {
				return historyPage{}, err
			}
			pages, err = splitHistory(events)
			if err != nil {
				return historyPage{}, err
			}
			if len(pages) == 1 {
				return historyPage{Events: pages[0]}, nil
			}
		}
		if owner.PrincipalID == "" || owner.InstallationID == "" {
			return historyPage{}, &rpckit.Error{Code: -32003, Message: "access denied"}
		}
		mu.Lock()
		defer mu.Unlock()
		if p.Cursor != "" {
			s, ok := cursors[p.Cursor]
			if !ok || s.owner != owner || s.id != p.ID || s.run != p.RunID {
				return historyPage{}, invalid("History cursor unavailable. Reload the thread.")
			}
			pages = s.pages
			s.timer.Stop()
			drop(p.Cursor)
		}
		page := historyPage{Events: pages[0]}
		pages[0] = nil
		if len(pages) > 1 {
			if retained+len(pages)-1 > 64 {
				return historyPage{}, &rpckit.Error{Code: -32000, Message: "History page capacity exceeded."}
			}
			// Retaining one page must not keep the entire native slice alive.
			if p.Cursor == "" {
				for i := 1; i < len(pages); i++ {
					pages[i] = slices.Clone(pages[i])
				}
			}
			key := uuid.NewString()
			page.Next = key
			timer := time.AfterFunc(time.Minute, func() { mu.Lock(); defer mu.Unlock(); drop(key) })
			cursors[key] = pending{owner, p.ID, p.RunID, pages[1:], timer}
			retained += len(pages) - 1
		}
		return page, nil
	}
}
