package aiproxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestObserveHTTP(t *testing.T) {
	const partial = "data: {\"type\":\"response.output_text.delta\"}\n\n"
	const last = "data: {\"type\":\"response.completed\"}\n\n"
	first := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, partial)
		w.(http.Flusher).Flush()
		select {
		case <-first:
		case <-time.After(2 * time.Second):
			t.Error("first payload not reported before EOF")
		}
		fmt.Fprint(w, last)
	}))
	defer upstream.Close()
	events := make(chan Progress, 8)
	const id = "iter_11111111-2222-3333-4444-555555555555"
	cfg := Config{OpenAIURL: upstream.URL, OpenAIKey: "secret"}
	cfg.Observe = func(thread, iteration string, socket bool) func(Progress) {
		if thread != "" || iteration != id || socket {
			t.Error("wrong lease identity")
		}
		return func(e Progress) {
			if e.First {
				first <- struct{}{}
			}
			events <- e
		}
	}
	p := start(t, filepath.Join(t.TempDir(), "state"), cfg)
	endpoint := prepare(t, p, "private-agent", id)["OPENAI_BASE_URL"]
	post(t, endpoint+"/responses", 200)
	post(t, endpoint+"/unknown", 404)
	p.Finished("private-agent", id)
	post(t, endpoint+"/responses", 403)
	want := []Progress{{First: true}, {Status: "ok", Bytes: int64(len(partial + last)), HTTPStatus: 200}, {Status: "rejected"}}
	for _, expected := range want {
		select {
		case got := <-events:
			if got != expected {
				t.Errorf("got %+v want %+v", got, expected)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing progress")
		}
	}
	if len(events) > 0 {
		t.Fatal("extra notification")
	}
}
