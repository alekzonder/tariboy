package transport

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/coder/websocket"
)

func getTicket(t *testing.T, client *http.Client, base, origin, bearer, body string, status int) string {
	t.Helper()
	q, err := http.NewRequestWithContext(t.Context(), "POST", base+"/ws-ticket", strings.NewReader(body))
	check(t, err)
	if origin != "" {
		q.Header.Set("Origin", origin)
	}
	q.Header.Set("Authorization", "Bearer "+bearer)
	res, err := client.Do(q)
	check(t, err)
	defer res.Body.Close()
	if res.StatusCode != status {
		t.Fatalf("ws-ticket status %d want %d", res.StatusCode, status)
	}
	if status != 200 {
		return ""
	}
	var out struct {
		Ticket  string
		Expires int `json:"expires_in"`
	}
	check(t, json.NewDecoder(res.Body).Decode(&out))
	raw, err := base64.RawURLEncoding.DecodeString(out.Ticket)
	if err != nil || len(raw) < 16 || out.Expires != 30 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("bad WS ticket response")
	}
	return out.Ticket
}

func browserDial(t *testing.T, client *http.Client, target, origin, ticket, token string) *websocket.Conn {
	t.Helper()
	h := http.Header{"Origin": {origin}}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	c, res, err := websocket.Dial(t.Context(), target, &websocket.DialOptions{HTTPClient: client, HTTPHeader: h, Subprotocols: []string{"tariboy.v1", "ticket." + ticket}})
	if err != nil {
		if res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Errorf("upgrade error %v", err)
		}
		return nil
	}
	if c.Subprotocol() != "tariboy.v1" || strings.Contains(res.Header.Get("Sec-WebSocket-Protocol"), ticket) {
		t.Error("unsafe selected protocol")
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func TestBrowserTicket(t *testing.T) {
	s, url, file := serve(t, new(rpckit.Registry), nil)
	base := "http" + strings.TrimPrefix(url, "ws")
	const rpc = `{"target":"rpc"}`
	const term = `{"target":"terminal","id":"run"}`
	mint := func(body string) string { return getTicket(t, http.DefaultClient, base, base, "valid", body, 200) }
	ticket := mint(rpc)
	results := make(chan *websocket.Conn, 2)
	for range 2 {
		go func() { results <- browserDial(t, http.DefaultClient, url+"/rpc", base, ticket, "") }()
	}
	first, second := await(t, results), await(t, results)
	if (first == nil) == (second == nil) {
		t.Fatal("ticket must upgrade exactly once")
	}
	for _, test := range []struct{ body, path, token string }{
		{rpc, "/terminal?id=run&cols=80&rows=24", ""},
		{term, "/terminal?id=other&cols=80&rows=24", ""},
		{`{"target":"terminal","id":"thread_a","run_id":"run_a"}`, "/terminal?id=thread_a&run_id=run_b&cols=80&rows=24", ""},
		{term, "/rpc", ""},
		{rpc, "/rpc", "valid"},
	} {
		if browserDial(t, http.DefaultClient, url+test.path, base, mint(test.body), test.token) != nil {
			t.Fatal("accepted mismatched ticket", test.path)
		}
	}
	getTicket(t, http.DefaultClient, base, "", "valid", rpc, 403)
	for _, invalid := range []string{`{"target":"terminal"}`, `{"target":"rpc","id":"run"}`, `{"target":"rpc","id":""}`, `{"target":"rpc","id":null}`, `{"target":"x"}`, `{"target":"rpc","secret":true}`} {
		getTicket(t, http.DefaultClient, base, base, "valid", invalid, 400)
	}
	a, b := net.Pipe()
	defer b.Close()
	s.terminal = terminalStub{conn: a}
	c := browserDial(t, http.DefaultClient, url+"/terminal?id=run&cols=80&rows=24", base, mint(term), "")
	if c == nil {
		t.Fatal("terminal ticket rejected")
	}
	closed := c.CloseRead(t.Context())
	ticket = mint(rpc)
	check(t, os.WriteFile(file, []byte("rotated"), 0600))
	if browserDial(t, http.DefaultClient, url+"/rpc", base, ticket, "") != nil {
		t.Fatal("stale bearer")
	}
	await(t, closed.Done())
}

func TestOrigins(t *testing.T) {
	s, _, _ := serve(t, new(rpckit.Registry), nil)
	for _, test := range []struct {
		path, method, headers string
		status                int
	}{
		{"/rpc", "POST", "authorization, content-type", 204},
		{"/openapi.json", "GET", "Authorization", 204},
		{"/api/modules/tasks/openrpc.json", "GET", "", 204},
		{"/api/modules/core/openrpc.json", "GET", "", 403},
		{"/rpc", "POST", "x-unknown", 403},
		{"/rpc", "DELETE", "", 403},
		{"/login", "POST", "", 403},
		{"/missing", "POST", "", 403},
	} {
		q := httptest.NewRequest("OPTIONS", "http://localhost"+test.path, nil)
		q.RemoteAddr = "127.0.0.1:1122"
		q.Header.Set("Origin", "http://localhost")
		q.Header.Set("Access-Control-Request-Method", test.method)
		if test.headers != "" {
			q.Header.Set("Access-Control-Request-Headers", test.headers)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, q)
		if w.Code != test.status || (w.Code == 204 && w.Header().Get("Access-Control-Allow-Methods") != test.method) {
			t.Errorf("%+v got %d", test, w.Code)
		}
	}
}

func TestTicketExpiryAndRateLimit(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	base := "http" + strings.TrimPrefix(url, "ws")
	mint := func(status int) string {
		return getTicket(t, http.DefaultClient, base, base, "valid", `{"target":"rpc"}`, status)
	}
	key := mint(200)
	s.tickets.mu.Lock()
	expired := s.tickets.pending[key]
	expired.expires = time.Now().Add(-time.Second)
	s.tickets.pending[key] = expired
	s.tickets.mu.Unlock()
	if browserDial(t, http.DefaultClient, url+"/rpc", base, key, "") != nil {
		t.Fatal("expired ticket accepted")
	}
	for range 29 {
		mint(200)
	}
	mint(429)
}

func TestOriginHeaders(t *testing.T) {
	const origin = "http://localhost:3000"
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	s.access.AllowedOrigins = []string{origin}
	base := "http" + strings.TrimPrefix(url, "ws")
	for _, test := range []struct {
		origins     []string
		status      int
		credentials string
	}{
		{[]string{origin}, 401, "true"},
		{[]string{base}, 401, ""},
		{[]string{"http://localhost:3001"}, 403, ""},
		{[]string{origin, base}, 403, ""},
		{[]string{"null"}, 403, ""},
		{[]string{"*"}, 403, ""},
	} {
		q := httptest.NewRequest("GET", base+"/openapi.json", nil)
		q.RemoteAddr = "127.0.0.1:1000"
		q.Header["Origin"] = test.origins
		q.Header.Set("X-Forwarded-Host", "localhost:3001")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, q)
		h := w.Header()
		if w.Code != test.status || h.Get("Access-Control-Allow-Credentials") != test.credentials || (w.Code == 401 && (h.Get("Access-Control-Allow-Origin") != test.origins[0] || h.Get("Vary") != "Origin")) || (w.Code == 403 && h.Get("Access-Control-Allow-Origin") != "") {
			t.Errorf("%v status %d headers %v", test, w.Code, h)
		}
	}
	ticket := getTicket(t, http.DefaultClient, base, origin, "valid", `{"target":"rpc"}`, 200)
	if browserDial(t, http.DefaultClient, url+"/rpc", base, ticket, "") != nil {
		t.Fatal("origin substitution")
	}
}
