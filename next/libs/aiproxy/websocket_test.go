package aiproxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestResponsesWebSocket(t *testing.T) {
	for _, provider := range []string{"codex", "openai"} {
		t.Run(provider, func(t *testing.T) {
			t.Run("continuation", func(t *testing.T) { checkContinuation(t, provider) })
			t.Run("limits", func(t *testing.T) { checkBudgetAndLease(t, provider) })
		})
	}
}

func responsesEndpoint(t *testing.T, p *Proxy, owner Owner, provider, upstream string) string {
	id := ""
	if provider == "openai" {
		id = "openai"
	}
	base := bindRoutes(t, p, owner, "run", map[string]Route{id: {Provider: provider, BaseURL: upstream + "/v1"}})
	if id != "" {
		base = strings.TrimSuffix(base, "/v1") + "/r/" + id + "/v1"
	}
	return strings.Replace(base, "http:", "ws:", 1) + "/responses"
}

func checkContinuation(t *testing.T, provider string) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("lost provider path or authorization")
		}
		w.Header().Set("X-Codex-Turn-State", "state")
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		for _, want := range []string{
			`{"type":"response.create","model":"example","input":[]}`,
			`{"type":"response.create","model":"example","previous_response_id":"resp_1","input":[]}`,
		} {
			_, got, err := conn.Read(r.Context())
			if err != nil || string(got) != want {
				t.Errorf("upstream request = %s, error = %v", got, err)
				return
			}
			if err := conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":2048,"input_tokens_details":{"cached_tokens":1024}}}}`)); err != nil {
				t.Error(err)
				return
			}
		}
		_, _, _ = conn.Read(r.Context())
	}))
	defer upstream.Close()

	owner := Owner{Thread: "thread_11111111-2222-3333-4444-555555555555"}
	turns := make(chan chan Progress, 4)
	cfg := Config{TranscriptBodies: true}
	cfg.Observe = func(thread, iteration string, socket bool) func(Progress) {
		if thread != owner.Thread || iteration != "" || !socket {
			t.Error("wrong socket identity")
		}
		turn := make(chan Progress, 4)
		turns <- turn
		return func(progress Progress) { turn <- progress }
	}
	p := start(t, filepath.Join(t.TempDir(), "state"), cfg)
	endpoint := responsesEndpoint(t, p, owner, provider, upstream.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if resp.Header.Get("X-Codex-Turn-State") != "state" {
		t.Fatal("proxy dropped upgrade turn state")
	}
	for i, extra := range []string{"", `,"previous_response_id":"resp_1"`} {
		msg := fmt.Sprintf(`{"type":"response.create","model":"example"%s,"input":[]}`, extra)
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		_, event, err := conn.Read(ctx)
		if err != nil || !strings.Contains(string(event), "response.completed") {
			t.Fatalf("response %d: %s (%v)", i, event, err)
		}
		if len(turns) != 1 {
			t.Fatal("expected one observer per turn")
		}
		turn := <-turns
		if len(turn) != 2 || <-turn != (Progress{First: true}) || <-turn != (Progress{Status: "ok", Bytes: int64(len(event)), HTTPStatus: 101}) {
			t.Fatal("invalid progress sequence")
		}
	}
	usage, err := p.UsageOwner(ctx, owner)
	if err != nil || usage.Requests != 2 || usage.CacheReadTokens != 2048 {
		t.Fatalf("continuation usage = %+v (%v)", usage, err)
	}
	page, err := p.Transcript(ctx, owner, 0, true)
	if err != nil || len(page.Calls) != 2 || !strings.Contains(string(page.Calls[1].Request), "previous_response_id") {
		t.Fatalf("expected two audited calls with continuation data, found %d (%v)", len(page.Calls), err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected shutdown to close the connection, got %v", err)
	}
}

func checkBudgetAndLease(t *testing.T, provider string) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprint(revoke), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				if _, _, err := conn.Read(r.Context()); err != nil {
					t.Error(err)
					return
				}
				if err := conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":2048}}}`)); err != nil {
					t.Error(err)
					return
				}
				if _, _, err := conn.Read(r.Context()); err == nil {
					t.Error("blocked call reached the provider")
				}
			}))
			defer upstream.Close()
			cfg := Config{InputPerMillion: 1000}
			if !revoke {
				cfg.IterationBudget = 1
			}
			p := start(t, filepath.Join(t.TempDir(), "state"), cfg)
			owner := Owner{Agent: "a", Iteration: "1"}
			endpoint := responsesEndpoint(t, p, owner, provider, upstream.URL)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, endpoint, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			request := []byte(`{"type":"response.create","model":"example","input":[]}`)
			if err := conn.Write(ctx, websocket.MessageText, request); err != nil {
				t.Fatal(err)
			}
			if _, _, err := conn.Read(ctx); err != nil {
				t.Fatal(err)
			}
			if revoke {
				p.FinishOwner(owner, "run")
			}
			if err := conn.Write(ctx, websocket.MessageText, request); err != nil {
				t.Fatal(err)
			}
			if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("expected the proxy to close the blocked connection, got %v", err)
			}
			usage, err := p.UsageOwner(ctx, owner)
			if err != nil || usage.Requests != 1 {
				t.Fatalf("usage after blocked request = %+v (%v)", usage, err)
			}
		})
	}
}

func TestOpenCodeUpgradeBoundaries(t *testing.T) {
	p := new(Proxy)
	const routes = `{"demo":{"Provider":"openai","BaseURL":"https://example.org/v1"},"other":{"Provider":"anthropic","BaseURL":"https://example.org/v1"}}`
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Upgrade", "websocket")
	for _, path := range []string{"/v1/responses", "/r/unknown/v1/responses", "/r/other/v1/responses", "/r/demo/v1/chat/completions", "/r/demo/v1/responses/compact"} {
		if _, ok := p.resolve(r, routes, path, &Call{}); ok {
			t.Errorf("accepted %s", path)
		}
	}
	if _, ok := p.resolve(r, "", "/v1/responses", &Call{}); ok {
		t.Error("legacy upgrade")
	}
	r.Header.Set("ChatGPT-Account-Id", "account")
	if _, ok := p.resolve(r, routes, "/r/demo/v1/responses", &Call{}); ok {
		t.Error("accepted ChatGPT routing")
	}
}

func TestObserveSocketCancellation(t *testing.T) {
	for _, event := range []string{"response.cancelled", "response.output_text.delta", "response.incomplete"} {
		t.Run(event, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer c.CloseNow()
				if _, _, err = c.Read(r.Context()); err != nil {
					t.Error(err)
					return
				}
				if err = writeSocket(r.Context(), c, []byte(fmt.Sprintf(`{"type":%q}`, event))); err != nil {
					t.Error(err)
					return
				}
				_, _, _ = c.Read(r.Context())
			}))
			defer upstream.Close()
			done := make(chan string, 1)
			cfg := Config{Observe: func(string, string, bool) func(Progress) {
				return func(progress Progress) {
					if !progress.First {
						done <- progress.Status
					}
				}
			}}
			p := start(t, filepath.Join(t.TempDir(), "state"), cfg)
			owner := Owner{Thread: "thread_11111111-2222-3333-4444-555555555555"}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, responsesEndpoint(t, p, owner, "codex", upstream.URL), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			if err = writeSocket(ctx, c, []byte(`{"type":"response.create"}`)); err != nil {
				t.Fatal(err)
			}
			if _, _, err = c.Read(ctx); err != nil {
				t.Fatal(err)
			}
			if event == "response.output_text.delta" {
				c.CloseNow()
			}
			want := "client_closed"
			if event == "response.incomplete" {
				want = "incomplete"
			}
			select {
			case status := <-done:
				if status != want {
					t.Errorf("status=%s want=%s", status, want)
				}
			case <-ctx.Done():
				t.Fatal("missing completion")
			}
			page, err := p.Transcript(ctx, owner, 0, false)
			if err != nil || len(page.Calls) != 1 || page.Calls[0].Status != "incomplete" || !page.Calls[0].Partial {
				t.Fatal("unexpected audit", page, err)
			}
		})
	}
}
