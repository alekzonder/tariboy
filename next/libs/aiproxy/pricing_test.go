package aiproxy

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCachePrices(t *testing.T) {
	const responses = `{"response":{"model":"gpt-4o","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":6},"output_tokens":2}}}`
	const chat = `{"usage":{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":6},"completion_tokens":2}}`
	const messages = `{"message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":4,"cache_read_input_tokens":6,"cache_creation_input_tokens":2}}}`
	for _, tc := range []struct {
		name, model, event string
		rate               float64
		want               Usage
	}{
		{"response overrides request", "other", responses, 0, Usage{Requests: 1, InputTokens: 10, CacheReadTokens: 6, OutputTokens: 2, CostUSD: 37.5e-6}},
		{"request model", "gpt-4o", chat, 0, Usage{Requests: 1, InputTokens: 10, CacheReadTokens: 6, OutputTokens: 2, CostUSD: 37.5e-6}},
		{"separate input", "other", messages, 0, Usage{Requests: 1, InputTokens: 4, CacheReadTokens: 6, CacheWriteTokens: 2, OutputTokens: 2, CostUSD: 51.3e-6}},
		{"explicit rate", "gpt-4o", responses, 2, Usage{Requests: 1, InputTokens: 10, CacheReadTokens: 6, OutputTokens: 2, CostUSD: 20e-6}},
		{"unknown exact model", "prefix/gpt-4o", chat, 0, Usage{Requests: 1, InputTokens: 10, CacheReadTokens: 6, OutputTokens: 2, UnpricedRequests: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "proxy")
			p := start(t, dir, Config{AutoPricing: true, InputPerMillion: tc.rate})
			var observed counts
			for _, event := range []string{tc.event, tc.event, `{"usage":{"output_tokens":2}}`} {
				if err := observed.observeEvent([]byte("data: " + event + "\n\n")); err != nil {
					t.Fatal(err)
				}
			}
			call := Call{Owner: Owner{Agent: "a", Iteration: "1"}, Model: tc.model}
			if !p.record(&call, observed) || call.Usage != tc.want {
				t.Fatalf("call %+v, want %+v", call, tc.want)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			p = start(t, dir, Config{InputPerMillion: 100})
			if got, err := p.Usage(t.Context(), "a", "1"); err != nil || got != tc.want {
				t.Fatal(got, err)
			}
		})
	}
}

func catalogFixture() string {
	var doc strings.Builder
	doc.WriteString(`{"gpt-4o":{"input_cost_per_token":0.000007,"aliases":["test-alias"]},"claude-sonnet-4-6":{"input_cost_per_token":0.000008},"claude-opus-4-8":{"output_cost_per_token":0.000009}`)
	for i := range 97 {
		fmt.Fprintf(&doc, `,"model%d":{"input_cost_per_token":0.000004,"cache_creation_input_token_cost":0.000005,"cache_read_input_token_cost":0}`, i)
	}
	return doc.String() + "}"
}

func TestPriceCatalog(t *testing.T) {
	doc := catalogFixture()
	dir := filepath.Join(t.TempDir(), "proxy")
	path := filepath.Join(dir, "litellm.json")
	p := start(t, dir, Config{AutoPricing: true})
	refresh := func(body string, status int) {
		t.Helper()
		p.refreshPrices(t.Context(), path, testTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != "GET" || req.URL.String() != "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json" || req.Body != nil || len(req.Header) != 0 {
				t.Fatalf("unexpected catalog request %v", req)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"https://example.invalid"}}}, nil
		}))
	}
	refresh(doc, 200)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	for _, bad := range []string{"{", `{"bad":{}}`, strings.Replace(doc, "0.000007", "-1", 1), strings.Replace(doc, "test-alias", "model2", 1), strings.Replace(doc, "gpt-4o", "missing", 1), doc + strings.Repeat(" ", 8<<20)} {
		refresh(bad, 200)
	}
	refresh(strings.Replace(doc, "0.000007", "0.000008", 1), 302)
	if got, err := os.ReadFile(path); err != nil || string(got) != doc {
		t.Fatal("last valid catalog lost", err)
	}
	check := func(p *Proxy) {
		t.Helper()
		call := Call{Owner: Owner{Agent: "a", Iteration: "1"}, Model: "test-alias"}
		if !p.record(&call, counts{in: 4, cacheRead: 2, cacheWrite: 1}) || call.Usage.CostUSD != 49e-6 {
			t.Fatal(call)
		}
		call.Model = "model1"
		if !p.record(&call, counts{in: 4, cacheRead: 2, cacheWrite: 1}) || call.Usage.CostUSD != 21e-6 {
			t.Fatal(call)
		}
	}
	check(p)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	p = start(t, dir, Config{AutoPricing: true})
	check(p)
	if got, err := p.Usage(t.Context(), "a", "1"); err != nil || got.Requests != 4 || got.CostUSD != 140e-6 || got.CacheReadTokens != 8 || got.CacheWriteTokens != 4 {
		t.Fatal(got, err)
	}
}

func TestDailyPriceRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "catalog")
		if err := os.WriteFile(path, []byte(catalogFixture()), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-23 * time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		p := &Proxy{cfg: Config{RefreshPrices: true}}
		p.startPricing(t.Context(), path, testTransport(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > 10*time.Second {
				t.Error("missing download deadline")
			}
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}))
		for want, delay := range []time.Duration{0, time.Hour, 24 * time.Hour} {
			time.Sleep(delay)
			synctest.Wait()
			if got := int(calls.Load()); got != want {
				t.Fatalf("got %d downloads, want %d", got, want)
			}
		}
	})
}

func TestUsageUpgrade(t *testing.T) {
	dir, db := priorProxyDB(t, 2)
	if _, err := db.Exec("INSERT INTO usage VALUES('a','1',4,8,2,500000000)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p := start(t, dir, Config{AutoPricing: true})
	call := Call{Owner: Owner{Agent: "a", Iteration: "1"}, Model: "new-model"}
	if !p.record(&call, counts{in: 4, cacheRead: 2, cacheWrite: 1}) {
		t.Fatal(call)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = start(t, dir, Config{InputPerMillion: 3})
	want := Usage{Requests: 5, InputTokens: 12, OutputTokens: 2, CostUSD: .5, CacheReadTokens: 2, CacheWriteTokens: 1, UnpricedRequests: 1}
	if got, err := p.UsageIterations(t.Context(), "a", []string{"1"}); err != nil || got != want {
		t.Fatal(got, err)
	}
}
