package aiproxy

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

func bindRoutes(t *testing.T, p *Proxy, o Owner, run string, routes map[string]Route) string {
	t.Helper()
	base, err := p.PrepareRoutes(t.Context(), o, run, routes)
	if err != nil || !strings.HasSuffix(base, "/v1") {
		t.Fatalf("route preparation failed: %v", err)
	}
	return base
}

func TestBoundRoutes(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "Bearer placeholder" {
			t.Error("lost auth or forwarded cookie")
		}
		switch r.URL.Path {
		case "/custom/responses":
			fmt.Fprint(w, `{"usage":{"input_tokens":2}}`)
		case "/custom/responses/compact":
			http.Redirect(w, r, "/trap", http.StatusTemporaryRedirect)
		case "/api/v2/chat/completions":
			fmt.Fprint(w, `{"usage":{"input_tokens":5}}`)
		default:
			t.Errorf("wrong endpoint %s", r.URL.Path)
		}
	}))
	defer up.Close()
	dir := filepath.Join(t.TempDir(), "state")
	cfg := Config{ActiveThread: func(id, run string) (bool, error) { return id == "a" && run == "first", nil }}
	p := start(t, dir, cfg)
	a, b := Owner{Thread: "a"}, Owner{Agent: "b", Iteration: "1"}
	codex := map[string]Route{"": {Provider: "codex", BaseURL: up.URL + "/custom"}}
	named := map[string]Route{"small": {Provider: "openai", BaseURL: up.URL + "/api/v2"}}
	first := bindRoutes(t, p, a, "first", codex)
	second := strings.TrimSuffix(bindRoutes(t, p, b, "1", named), "/v1") + "/r/small/v1"
	if _, err := p.PrepareRoutes(t.Context(), a, "first", named); err == nil {
		t.Fatal("live lease rebound")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = start(t, dir, cfg)
	if first != bindRoutes(t, p, a, "first", codex) {
		t.Fatal("lost route after restart")
	}
	post(t, first+"/responses", 200)
	post(t, first+"/responses/compact", 502)
	post(t, first+"/messages", 404)
	post(t, first+"/%72esponses", 403)
	post(t, strings.TrimSuffix(first, "/v1")+"/r/small/v1/chat/completions", 404)
	post(t, strings.Replace(second, "small", "other", 1)+"/chat/completions", 404)
	post(t, second+"/chat/completions", 200)
	fresh := bindRoutes(t, p, a, "second", codex)
	p.FinishOwner(a, "first")
	post(t, first+"/responses", 403)
	post(t, fresh+"/responses", 200)
	if calls.Load() != 4 {
		t.Fatal("upstream calls", calls.Load())
	}
	for owner, n := range map[Owner]int64{a: 4, b: 5} {
		u, err := p.UsageOwner(t.Context(), owner)
		if err != nil || u.InputTokens != n {
			t.Fatal(owner, u, err)
		}
	}
}

func TestCodexTurnStateRoundTrip(t *testing.T) {
	const prompt = `{"model":"example","prompt_cache_key":"stable","input":[]}`
	const sticky = "test-sticky"
	for _, tc := range []struct {
		name, path, contentType string
	}{
		{"sse", "/responses", "text/event-stream"},
		{"compact", "/responses/compact", "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != prompt {
					t.Error("proxy changed the Responses request")
				}
				cached := 0
				if r.Header.Get("X-Codex-Turn-State") == sticky {
					cached = 1024
				}
				w.Header().Set("X-Codex-Turn-State", sticky)
				w.Header().Set("Content-Type", tc.contentType)
				usage := fmt.Sprintf(`{"input_tokens":2048,"input_tokens_details":{"cached_tokens":%d}}`, cached)
				if tc.name == "sse" {
					fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":%s}}\n\n", usage)
				} else {
					fmt.Fprintf(w, `{"usage":%s}`, usage)
				}
			}))
			defer up.Close()
			p := start(t, filepath.Join(t.TempDir(), "state"), Config{})
			owner := Owner{Thread: "a"}
			base := bindRoutes(t, p, owner, "run", map[string]Route{"": {Provider: "codex", BaseURL: up.URL}})
			hc := &http.Client{Timeout: 5 * time.Second}
			var state string
			for range 2 {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+tc.path, strings.NewReader(prompt))
				if err != nil {
					t.Fatal(err)
				}
				if state != "" {
					req.Header.Set("X-Codex-Turn-State", state)
				}
				resp, err := hc.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("Responses status %d, read error %v", resp.StatusCode, err)
				}
				state = resp.Header.Get("X-Codex-Turn-State")
				if state != sticky {
					t.Fatalf("turn state = %q, want %q", state, sticky)
				}
			}
			u, err := p.UsageOwner(t.Context(), owner)
			if err != nil || u.CacheReadTokens != 1024 {
				t.Fatalf("expected a cache read on replay, got %+v, %v", u, err)
			}
		})
	}
}

func TestRouteValidation(t *testing.T) {
	p := start(t, filepath.Join(t.TempDir(), "state"), Config{})
	for _, routes := range []map[string]Route{
		nil, {}, {"": {Provider: "openai"}}, {"x": {Provider: "codex"}},
		{"": {Provider: "cursor", BaseURL: "https://example.org"}},
		{"../x": {Provider: "openai", BaseURL: "https://example.org"}},
		{"": {Provider: "codex", BaseURL: "http://example.org"}},
		{"": {Provider: "codex", BaseURL: "https://secret@example.org"}},
		{"": {Provider: "codex", BaseURL: "https://example.org?token=secret"}},
		{"": {Provider: "anthropic", BaseURL: "https://example.org/../evil"}},
	} {
		if _, err := p.PrepareRoutes(t.Context(), Owner{Thread: "a"}, "run", routes); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe routes accepted or exposed", err)
		}
	}
}

func priorProxyDB(t *testing.T, version int64) (string, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "proxy.db")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := fs.Sub(migrations, "migrations/sqlite")
	if err != nil {
		t.Fatal(err)
	}
	g, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.UpTo(t.Context(), version); err != nil {
		t.Fatal(err)
	}
	return dir, db
}

func TestRouteUpgrade(t *testing.T) {
	dir, db := priorProxyDB(t, 1)
	if _, err := db.Exec("INSERT INTO listener VALUES(1,'127.0.0.1:0')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO leases VALUES('a','1','legacy')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p := start(t, dir, Config{})
		if !strings.HasSuffix(prepare(t, p, "a", "1")["OPENAI_BASE_URL"], "/legacy/v1") {
			t.Fatal("legacy lease lost")
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClientCredentials(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "sk-native" || r.Header.Get("Anthropic-Version") != "2023-06-01" || r.URL.RawQuery != "beta=true" {
			t.Error("wrong credentials or protocol")
		}
		switch calls.Load() {
		case 1:
			fmt.Fprint(w, `{"model":"sk-native","content":"safe"}`)
		case 2:
			fmt.Fprint(w, `{"content":"sk\u002dnative"}`)
		case 3:
			w.WriteHeader(429)
			fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(401)
			fmt.Fprint(w, `{}`)
		}
	}))
	defer up.Close()
	o := Owner{Thread: "t"}
	p := start(t, filepath.Join(t.TempDir(), "state"), Config{TranscriptBodies: true})
	base := bindRoutes(t, p, o, "run", map[string]Route{"": {Provider: "anthropic", BaseURL: up.URL}})
	token := strings.Split(base, "/")[3]
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{}`, 200}, {`{}`, 200},
		{`{"max_tokens":1,"messages":[{"role":"user","content":"quota"}]}`, 429},
		{`{}`, 401},
		{`{"text":"` + token + `"}`, 400},
		{fmt.Sprintf(`{"text":"\u%04x%s"}`, token[0], token[1:]), 400},
	} {
		r, _ := http.NewRequestWithContext(t.Context(), "POST", base+"/messages?beta=true&token=bad", strings.NewReader(tc.body))
		r.Header.Set("X-Api-Key", "sk-native")
		r.Header.Set("Anthropic-Version", "2023-06-01")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatal(resp.StatusCode, tc.status)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("wrong number of upstream calls", calls.Load())
	}
	page, err := p.Transcript(t.Context(), o, 0, true)
	if err != nil || len(page.Calls) != 6 {
		t.Fatal("missing audit", err, len(page.Calls))
	}
	for _, i := range []int{0, 1, 4, 5} {
		c := page.Calls[i]
		if c.Bodies || c.Model != "" || c.Request != nil || c.Response != nil {
			t.Fatal("stored credential", i)
		}
	}
	if page.Calls[2].Status != "quota_probe" || page.Calls[3].Status != "auth_error" {
		t.Fatal("incorrect failure classification")
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFixedDestinations(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer test-login" || r.Header.Get("X-Api-Key") != "" || r.ProtoMajor != 2 {
			t.Error("wrong auth or protocol")
		}
		switch r.URL.RequestURI() {
		case "/backend-api/codex/models?client_version=1.2.3", "/backend-api/codex/responses":
			if r.Header.Get("ChatGPT-Account-Id") != "test-account" || r.Host != "chatgpt.com" {
				t.Error("lost chatgpt binding")
			}
			fmt.Fprint(w, `{"usage":{"input_tokens":2}}`)
		case "/agent.v1.AgentService/Run":
			if r.Host != "api2.cursor.sh" {
				t.Error("wrong cursor destination")
			}
			w.Header().Set("Content-Type", "application/connect+proto")
			w.Header().Set("Trailer", "Grpc-Status")
			io.CopyN(w, r.Body, 2)
			w.(http.Flusher).Flush()
			io.Copy(w, r.Body)
			w.Header().Set("Grpc-Status", "0")
		default:
			t.Errorf("unknown upstream %s", r.URL.Path)
		}
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	defer up.Close()
	old := client.Transport
	client.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		x := r.Clone(r.Context())
		x.URL.Host = strings.TrimPrefix(up.URL, "https://")
		return up.Client().Transport.RoundTrip(x)
	})
	t.Cleanup(func() { client.Transport = old })
	p := start(t, filepath.Join(t.TempDir(), "state"), Config{TranscriptBodies: true, VerifyPeer: func(token, remote, local string) bool { return strings.HasPrefix(token, "p_") }})
	a, b := Owner{Thread: "a"}, Owner{Thread: "b"}
	codex := bindRoutes(t, p, a, "run", map[string]Route{"": {Provider: "codex"}})
	cursor := strings.TrimSuffix(bindRoutes(t, p, b, "run", map[string]Route{"": {Provider: "cursor", Public: true}}), "/v1")
	if !strings.HasPrefix(strings.Split(cursor, "/")[3], "p_") {
		t.Fatal("public ID indistinguishable from lease")
	}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	h2 := &http.Client{Transport: &http.Transport{Protocols: protocols}, Timeout: 5 * time.Second}
	defer h2.CloseIdleConnections()
	for _, tc := range []struct {
		method, url string
		account     bool
		want        int
	}{
		{"GET", codex + "/models?client_version=1.2.3", true, 200},
		{"POST", codex + "/responses", true, 200},
		{"POST", codex + "/messages", true, 404},
		{"POST", codex + "/chat/completions", true, 404},
		{"GET", codex + "/responses", true, 404},
		{"POST", codex + "/responses/../messages", true, 404},
		{"POST", cursor + "/agent.v1.AgentService/Run", true, 404},
		{"POST", cursor + "/other.v1.Service/Run", false, 404},
		{"POST", cursor + "/agent.v1.AgentService/Run", false, 200},
	} {
		var request io.Reader = strings.NewReader("{}")
		var tail *io.PipeWriter
		if tc.want == 200 && !tc.account {
			in, out := io.Pipe()
			defer out.Close()
			tail = out
			request = io.MultiReader(request, in)
		}
		r, _ := http.NewRequestWithContext(t.Context(), tc.method, tc.url, request)
		r.Header.Set("Authorization", "Bearer test-login")
		r.Header.Set("X-Api-Key", "foreign")
		if tc.account {
			r.Header.Set("ChatGPT-Account-Id", "test-account")
		} else {
			r.Header.Set("Content-Type", "application/connect+proto")
		}
		resp, err := h2.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if tail != nil {
			var first [2]byte
			if _, err := io.ReadFull(resp.Body, first[:]); err != nil || string(first[:]) != "{}" {
				t.Fatal("Connect response waited for upload EOF", err)
			}
			if _, err := io.WriteString(tail, "next"); err != nil {
				t.Fatal(err)
			}
			tail.Close()
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.ProtoMajor != 2 || resp.StatusCode != tc.want {
			t.Fatal("wrong status", resp.StatusCode, tc.want, err)
		}
		if tail != nil && (resp.Trailer.Get("Grpc-Status") != "0" || string(body) != "next") {
			t.Fatal("lost Connect body or trailers")
		}
	}
	if calls.Load() != 3 {
		t.Fatal("upstream calls", calls.Load())
	}
	if u, err := p.UsageOwner(t.Context(), a); err != nil || u.Requests != 1 || u.InputTokens != 2 {
		t.Fatal("catalog charged", u, err)
	}
	page, err := p.Transcript(t.Context(), b, 0, true)
	if err != nil || len(page.Calls) == 0 || page.Calls[len(page.Calls)-1].Bodies {
		t.Fatal("wrong cursor audit", err)
	}
}
