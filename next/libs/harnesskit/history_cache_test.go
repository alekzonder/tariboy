package harnesskit

import (
	"testing"
	"time"
)

func TestHistoryCache(t *testing.T) {
	events := make([]Event, 105)
	for i := range events {
		events[i].Seq = uint64(i + 1)
	}
	first, err := PageHistory(events, "")
	if err != nil {
		t.Fatal(err)
	}
	var cache HistoryCache
	if _, ok := cache.Get("a", first.Next); ok {
		t.Fatal("empty hit")
	}
	cache.Page("a", events, "")
	for _, key := range []string{"a", "b"} {
		if _, ok := cache.Get(key, ""); ok {
			t.Fatal("head hit")
		}
	}
	if _, ok := cache.Get("b", first.Next); ok {
		t.Fatal("wrong session")
	}
	if _, ok := cache.Get("a", "bad"); ok {
		t.Fatal("invalid cursor")
	}
	page, ok := cache.Get("a", first.Next)
	if !ok || len(page.Events) != 50 || page.Events[0].Seq != 6 {
		t.Fatal(page, ok)
	}
	last, err := PageHistory(events, page.Next)
	if err != nil || len(last.Events) != 5 || last.Next != "" {
		t.Fatal(last, err)
	}
	cache.Page("a", events[:2], "")
	if _, ok := cache.Get("a", first.Next); ok {
		t.Fatal("cached stale head")
	}
	cache.Page("a", events, "")
	cache.mu.Lock()
	cache.expires = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	if _, ok := cache.Get("a", first.Next); ok {
		t.Fatal("expired hit")
	}
}
