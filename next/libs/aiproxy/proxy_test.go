package aiproxy

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProxyMigration(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "proxy.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`
		CREATE TABLE ai_requests(agent TEXT, iteration TEXT, id INTEGER, metadata BLOB, PRIMARY KEY(agent, iteration,id));
		INSERT INTO ai_requests VALUES('a','1',4,NULL);
		CREATE TABLE usage(agent TEXT, iteration TEXT, requests INTEGER, input INTEGER, output INTEGER, nanos INTEGER, PRIMARY KEY(agent, iteration));
		INSERT INTO usage VALUES('a','1',4,8,2,500000000);`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	p := start(t, dir, Config{})
	if u, err := p.Usage(t.Context(), "a", "1"); err != nil || u != (Usage{Requests: 4, InputTokens: 8, OutputTokens: 2, CostUSD: .5}) {
		t.Fatal(u, err)
	}
	c := Call{Owner: Owner{Agent: "a", Iteration: "1"}}
	if err := p.save(&c); err != nil || c.ID != 5 {
		t.Fatal(c.ID, err)
	}
	if _, err := p.db.Exec("INSERT INTO goose_db_version(version_id,is_applied) VALUES(999999999999999,1)"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err := database(dir); err == nil {
		db.Close()
		t.Fatal("opened newer proxy schema")
	}
}

func start(t *testing.T, dir string, cfg Config) *Proxy {
	t.Helper()
	p, err := Open(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return p
}
func prepare(t *testing.T, p *Proxy, a, i string) map[string]string {
	t.Helper()
	env, err := p.Prepare(t.Context(), a, i, "codex")
	if err != nil || env["OPENAI_API_KEY"] == "" || env["ANTHROPIC_API_KEY"] == "" || strings.Contains(fmt.Sprint(env), "secret") {
		t.Fatalf("bad environment: %v", err)
	}
	return env
}
func post(t *testing.T, endpoint string, status int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", endpoint, strings.NewReader(`{"model":"example"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer placeholder")
	req.Header.Set("Cookie", "private")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status || strings.Contains(string(data), "secret") {
		t.Fatalf("got status %d want %d, body %s err %v", resp.StatusCode, status, data, err)
	}
	return string(data)
}
func TestProxy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proxy")
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("cookie forwarded")
		}
		switch r.URL.Path {
		case "/v1/responses":
			if r.Header.Get("Authorization") != "Bearer secret-openai" {
				t.Error("openai auth")
			}
			fmt.Fprint(w, `{"usage":{"input_tokens":2,"output_tokens":3}}`)
		case "/v1/messages":
			if r.Header.Get("x-api-key") != "secret-anthropic" || r.Header.Get("Authorization") != "" {
				t.Error("anthropic auth")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"message\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\ndata: {\"usage\":{\"output_tokens\":4}}\n\n")
		case "/v1/chat/completions":
			http.Error(w, "secret-openai", http.StatusUnauthorized)
		default:
			t.Errorf("unknown path %q", r.URL.Path)
		}
	}))
	defer provider.Close()
	cfg := Config{OpenAIURL: provider.URL, AnthropicURL: provider.URL + "/v1", OpenAIKey: "secret-openai", AnthropicKey: "secret-anthropic", InputPerMillion: 1, OutputPerMillion: 2, IterationBudget: .000008, AgentBudget: .000017}
	p := start(t, dir, cfg)
	env := prepare(t, p, "a", "1")
	endpoint := env["TARIBOY_PROXY_URL"] + "/responses"
	post(t, endpoint, 200)
	post(t, endpoint, 429)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = start(t, dir, cfg)
	post(t, endpoint, 429)
	other := prepare(t, p, "a", "2")
	if !strings.Contains(post(t, other["ANTHROPIC_BASE_URL"]+"/v1/messages", 200), "output_tokens") {
		t.Error("missing stream")
	}
	post(t, prepare(t, p, "a", "3")["OPENAI_BASE_URL"]+"/responses", 429)
	u, err := p.Usage(t.Context(), "a", "")
	if err != nil || u != (Usage{Requests: 2, InputTokens: 3, OutputTokens: 7, CostUSD: .000017}) {
		t.Fatalf("%+v %v", u, err)
	}
	p.Finished("a", "1")
	post(t, endpoint, 403)
	b := prepare(t, p, "b", "1")["OPENAI_BASE_URL"]
	post(t, b+"/chat/completions", 401)
	post(t, b+"/responses", 200)
	if err := filepath.WalkDir(dir, func(path string, f fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := f.Info()
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("insecure state")
		}
		if f.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), "secret-") {
			t.Fatal("unsafe storage")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestUnsafeConfig(t *testing.T) {
	for _, cfg := range []Config{{Listen: "0.0.0.0:0"}, {OpenAIURL: "http://example.org"}, {AgentBudget: -1}} {
		if p, err := Open(filepath.Join(t.TempDir(), "proxy"), cfg); err == nil {
			p.Close()
			t.Fatal("accepted unsafe config")
		}
	}
}
func TestCloseCancelsStream(t *testing.T) {
	done := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer provider.Close()
	p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "key"})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", prepare(t, p, "a", "i")["TARIBOY_PROXY_URL"]+"/responses", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("provider still active")
	}
}

func TestChatStreamRequestsUsage(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"include_usage":true`) || !strings.Contains(string(body), `"model":"example"`) {
			t.Errorf("missing usage option or model: %s", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "private"})
	endpoint := prepare(t, p, "a", "1")["OPENAI_BASE_URL"] + "/chat/completions"
	resp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"model":"example","stream":true,"stream_options":{"include_usage":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	u, err := p.Usage(t.Context(), "", "1")
	if err != nil || u.InputTokens != 100 || u.OutputTokens != 20 {
		t.Fatalf("%+v %v", u, err)
	}
}

func TestStartupReconcilesLeases(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proxy")
	p := start(t, dir, Config{})
	expired := prepare(t, p, "a", "1")["TARIBOY_PROXY_URL"]
	active := prepare(t, p, "b", "2")["TARIBOY_PROXY_URL"]
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if q, err := Open(dir, Config{Active: func(a, i string) (bool, error) { return false, context.Canceled }}); err == nil {
		q.Close()
		t.Fatal("opened without verifying active leases")
	}
	p = start(t, dir, Config{Active: func(a, i string) (bool, error) { return a == "b" && i == "2", nil }})
	post(t, expired+"/responses", 403)
	if active != prepare(t, p, "b", "2")["TARIBOY_PROXY_URL"] {
		t.Fatal("lost active lease")
	}
}

func TestProviderErrorPayloads(t *testing.T) {
	for name, body := range map[string]string{
		"json":      `{"error":{"message":"secret-key"}}`,
		"event":     "event: error\ndata: {\"diagnostic\":\"secret-key\"}\n\n",
		"nested":    "event: response.failed\ndata: {\"response\":{\"error\":{\"message\":\"secret-key\"}}}\n\n",
		"malformed": "event: message\ndata: {\n\n",
		"empty":     "",
		"oversized": strings.Repeat("x", maxResponse+1),
	} {
		t.Run(name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if name != "json" {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				io.WriteString(w, body)
			}))
			defer provider.Close()
			p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "secret-key"})
			post(t, prepare(t, p, "a", "1")["OPENAI_BASE_URL"]+"/responses", 502)
		})
	}
}

func TestInterruptedStream(t *testing.T) {
	for name, tail := range map[string]string{"error": "data: {\"type\":\"error\",\"message\":\"secret-key\"}\n\n", "malformed": "data: {\n\n", "disconnect": ""} {
		t.Run(name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if name == "disconnect" {
					w.Header().Set("Content-Length", "1000")
				}
				fmt.Fprint(w, "data: {\"usage\":{\"input_tokens\":3},\"error\":null}\n\n"+tail)
			}))
			defer provider.Close()
			p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "secret-key"})
			resp, err := http.Post(prepare(t, p, "a", "1")["OPENAI_BASE_URL"]+"/responses", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err == nil || !strings.Contains(string(data), "input_tokens") || strings.Contains(string(data), "secret-key") {
				t.Fatalf("expected interrupted stream without diagnostic, got %q %v", data, err)
			}
			u, err := p.Usage(t.Context(), "a", "1")
			if err != nil || u.InputTokens != 3 {
				t.Fatalf("lost usage %+v %v", u, err)
			}
		})
	}
}

func TestReportedUsageCountsTowardBudget(t *testing.T) {
	const failed = `{"error":{"message":"secret-key"},"usage":{"input_tokens":3}}`
	for _, tc := range []struct {
		name, body   string
		status, want int
	}{
		{"failed JSON", failed, 200, 502},
		{"HTTP failure", failed, 400, 400},
		{"failed event", "event: response.failed\ndata: {\"response\":" + failed + "}\n\n", 200, 502},
		{"multiline event", "event: message\ndata: {\"usage\":\ndata: {\"input_tokens\":3}}\n\n", 200, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(tc.body, "event:") {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer provider.Close()
			p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "secret-key", InputPerMillion: 1, AgentBudget: .000003})
			endpoint := prepare(t, p, "a", "1")["OPENAI_BASE_URL"] + "/responses"
			if body := post(t, endpoint, tc.want); tc.want == 200 && body != tc.body {
				t.Fatalf("stream changed: %q", body)
			}
			post(t, endpoint, 429)
		})
	}
}

func TestRemoveAgent(t *testing.T) {
	ctx := t.Context()
	base := filepath.Join(t.TempDir(), "proxy")
	p := start(t, base, Config{})
	for _, name := range []string{"bob", "alice", ""} {
		if _, err := p.db.Exec("INSERT INTO usage(agent, iteration, requests, input, output, nanos) VALUES(?, '1', 1, 0, 0, 0)", name); err != nil {
			t.Fatal(err)
		}
		if _, err := p.db.Exec("INSERT INTO ai_requests VALUES(?, '1', 1, NULL)", name); err != nil {
			t.Fatal(err)
		}
	}
	p.inflight["bob"] = 1
	if err := p.RemoveAgent(ctx, "bob", func() error { t.Fatal("removed during request"); return nil }); err == nil {
		t.Fatal("expected busy")
	}
	delete(p.inflight, "bob")
	if err := p.RemoveAgent(ctx, "bob", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"usage", "ai_requests", "audit_heads"} {
		var n, other int
		if err := p.db.QueryRow("SELECT count(*),sum(agent!='bob') FROM "+table).Scan(&n, &other); err != nil || n != 2 || other != 2 {
			t.Fatal(table, n, other, err)
		}
	}

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveOfflineAgent(ctx, base, "alice", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	p = start(t, base, Config{})
	if u, err := p.Usage(ctx, "alice", ""); err != nil || u.Requests != 0 {
		t.Fatal(u, err)
	}
}

func TestResponsesStreamWithoutEventStreamHeader(t *testing.T) {
	const events = "event: response.created\ndata: {\"type\":\"response.created\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":7}}}\n\n"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, events)
	}))
	defer provider.Close()
	p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "test"})
	endpoint := prepare(t, p, "a", "1")["TARIBOY_PROXY_URL"] + "/responses"
	if got := post(t, endpoint, 200); got != events {
		t.Fatalf("stream changed: %q", got)
	}
	u, err := p.Usage(t.Context(), "a", "1")
	if err != nil || u.Requests != 1 || u.InputTokens != 3 || u.OutputTokens != 7 {
		t.Fatal(u, err)
	}
}

func TestResponsesModelErrorKeepsOnlyTheCode(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"detail":"secret-key","error":{"code":"model_not_found","message":"secret-key"}}`)
	}))
	defer provider.Close()
	p := start(t, filepath.Join(t.TempDir(), "proxy"), Config{OpenAIURL: provider.URL, OpenAIKey: "secret-key"})
	got := post(t, prepare(t, p, "a", "1")["OPENAI_BASE_URL"]+"/responses", 400)
	if !strings.Contains(got, "model_not_found") || strings.Contains(got, "secret-key") {
		t.Fatal(got)
	}
}
