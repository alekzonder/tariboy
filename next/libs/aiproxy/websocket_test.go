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

func TestCodexWebSocketContinuation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

	p := start(t, filepath.Join(t.TempDir(), "state"), Config{TranscriptBodies: true})
	owner := Owner{Thread: "a"}
	base := bindRoutes(t, p, owner, "run", map[string]Route{"": {Provider: "codex", BaseURL: upstream.URL}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, strings.Replace(base, "http:", "ws:", 1)+"/responses", nil)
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

func TestCodexWebSocketRechecksBudgetAndLease(t *testing.T) {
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
			base := bindRoutes(t, p, owner, "run", map[string]Route{"": {Provider: "codex", BaseURL: upstream.URL}})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, strings.Replace(base, "http:", "ws:", 1)+"/responses", nil)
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
