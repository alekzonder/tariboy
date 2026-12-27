package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/coder/websocket"
)

func TestSecure(t *testing.T) {
	base := t.TempDir()
	o := authkit.Options{ServerNames: "127.0.0.1"}
	secret, err := authkit.Init(base, o)
	check(t, err)
	store, err := authkit.Open(base, o)
	check(t, err)
	defer store.Close()
	root := authkit.Principal{Root: true}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	s, err := New(&core.Runtime{}, new(rpckit.Registry), nil, Access{Kind: Public, Store: store, Logger: logger, AllowedOrigins: []string{"https://browser.example"}}, nil)
	check(t, err)
	defer s.Close()
	a, b := net.Pipe()
	defer b.Close()
	s.terminal = terminalStub{conn: a}
	h := httptest.NewUnstartedServer(s)
	h.TLS, err = store.TLS()
	check(t, err)
	h.StartTLS()
	defer h.Close()
	issue := func(user, device string) (*http.Client, string, string) {
		if device == "dev" {
			_, err := store.Do(root, authkit.Request{Action: "user.create", User: user, Password: "pass"})
			check(t, err)
		}
		data, err := store.Do(root, authkit.Request{Action: "cert.issue", User: user, Name: device})
		check(t, err)
		raw, err := json.Marshal(data)
		check(t, err)
		var m map[string]string
		check(t, json.Unmarshal(raw, &m))
		cert, err := tls.X509KeyPair([]byte(m["cert"]), []byte(m["key"]))
		check(t, err)
		ca := x509.NewCertPool()
		ca.AppendCertsFromPEM([]byte(m["ca"]))
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca, Certificates: []tls.Certificate{cert}}}}
		t.Cleanup(c.CloseIdleConnections)
		res, err := c.Post(h.URL+"/login", "application/json", strings.NewReader(`{"user":"`+user+`","password":"pass"}`))
		check(t, err)
		defer res.Body.Close()
		var login struct{ Token string }
		check(t, json.NewDecoder(res.Body).Decode(&login))
		return c, login.Token, m["id"]
	}
	client, token, id := issue("alice", "dev")
	bobClient, bob, _ := issue("bob", "dev")
	t.Run("bound browser credential", func(t *testing.T) {
		second, sessionToken, _ := issue("bob", "other")
		const origin = "https://browser.example"
		const body = `{"target":"rpc"}`
		url := "wss" + strings.TrimPrefix(h.URL, "https") + "/rpc"
		ticket := getTicket(t, second, h.URL, origin, sessionToken, body, 200)
		if browserDial(t, bobClient, url, origin, ticket, "") != nil {
			t.Fatal("ticket accepted with a different certificate")
		}
		if strings.Contains(logs.String(), ticket) || strings.Contains(logs.String(), sessionToken) {
			t.Error("credential leaked in logs")
		}
		c := browserDial(t, second, url, origin, getTicket(t, second, h.URL, origin, sessionToken, body, 200), "")
		if c == nil {
			t.Fatal("valid ticket rejected")
		}
		closed := c.CloseRead(t.Context())
		ticket = getTicket(t, second, h.URL, origin, sessionToken, body, 200)
		q, err := http.NewRequest("POST", h.URL+"/auth", strings.NewReader(`{"action":"logout"}`))
		check(t, err)
		q.Header.Set("Authorization", "Bearer "+sessionToken)
		res, err := second.Do(q)
		check(t, err)
		res.Body.Close()
		if res.StatusCode != 200 || browserDial(t, second, url, origin, ticket, "") != nil {
			t.Fatal("session revocation failed")
		}
		await(t, closed.Done())
	})
	t.Run("token revokes itself", func(t *testing.T) {
		data, err := store.Do(root, authkit.Request{Action: "token.create", User: "alice", Name: "temporary"})
		check(t, err)
		apiToken := data.(map[string]string)
		for _, want := range []int{http.StatusOK, http.StatusUnauthorized} {
			q, err := http.NewRequest("POST", h.URL+"/auth", strings.NewReader(`{"action":"token.revoke","id":"`+apiToken["id"]+`"}`))
			check(t, err)
			q.Header.Set("Authorization", "Bearer "+apiToken["token"])
			res, err := client.Do(q)
			check(t, err)
			res.Body.Close()
			if res.StatusCode != want {
				t.Errorf("status %d want %d", res.StatusCode, want)
			}
		}
		if !strings.Contains(logs.String(), "object="+apiToken["id"]+" success=true") {
			t.Error("missing successful token revocation audit")
		}
	})
	t.Run("delete audit", func(t *testing.T) {
		user, err := store.Do(root, authkit.Request{Action: "user.create", User: "eve", Password: "pass"})
		check(t, err)
		q := httptest.NewRequest("POST", "/auth", strings.NewReader(`{"action":"user.delete","user":"eve"}`))
		w := httptest.NewRecorder()
		s.manage(w, q, &root)
		if w.Code != http.StatusOK || !strings.Contains(logs.String(), "action=user.delete subject=root object="+user.(map[string]string)["id"]+" success=true") {
			t.Error("missing deleted user ID in audit")
		}
	})
	touched := func() string {
		data, err := store.Do(root, authkit.Request{Action: "session.list", User: "alice"})
		check(t, err)
		return data.([]map[string]string)[0]["touched"]
	}
	before := touched()
	for _, tc := range []struct {
		token, origin string
		want          int
	}{
		{secret, "", 401}, {bob, "", 401}, {token, h.URL, 403}, {bob, "https://other", 403},
	} {
		q, err := http.NewRequest("POST", h.URL+"/auth", strings.NewReader(`{"action":"user.list"}`))
		check(t, err)
		q.Header.Set("Authorization", "Bearer "+tc.token)
		if tc.origin != "" {
			q.Header.Set("Origin", tc.origin)
		}
		res, err := client.Do(q)
		check(t, err)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("status %d want %d", res.StatusCode, tc.want)
		}
	}
	if before != touched() {
		t.Error("denied action renewed session")
	}
	for s.attempts.allow("127.0.0.1:1") {
	}
	response, err := client.Post(h.URL+"/login", "application/json", strings.NewReader(`{"user":"alice","password":"sensitive"}`))
	check(t, err)
	response.Body.Close()
	if response.StatusCode != 429 || !strings.Contains(logs.String(), "action=bearer") || !strings.Contains(logs.String(), "action=limited") || strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "sensitive") {
		t.Error("missing or unsafe audit record")
	}
	url := "wss" + strings.TrimPrefix(h.URL, "https")
	headers := http.Header{"Authorization": {"Bearer " + token}, "Origin": {h.URL}}
	peer, err := rpckit.Dial(t.Context(), url+"/rpc", client, headers, nil)
	check(t, err)
	defer peer.Close()
	ws, _, err := websocket.Dial(t.Context(), url+"/terminal?id=run&cols=80&rows=24", &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers})
	check(t, err)
	defer ws.CloseNow()
	closed := ws.CloseRead(t.Context())
	_, err = store.Do(root, authkit.Request{Action: "cert.revoke", ID: id})
	check(t, err)
	await(t, peer.Done())
	await(t, closed.Done())
}

func TestAdminOrigin(t *testing.T) {
	q := httptest.NewRequest("POST", "http://127.0.0.1:8000/proof", nil)
	q.RemoteAddr = "127.0.0.1:1234"
	q = q.WithContext(context.WithValue(q.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8000}))
	if !(Access{Kind: Admin}).allowed(q) {
		t.Fatal("valid admin access")
	}
	q.Header.Set("Origin", "http://"+q.Host)
	if (Access{Kind: Admin}).allowed(q) {
		t.Fatal("admin origin")
	}
}

func TestExpiredPeerChain(t *testing.T) {
	leaf := &x509.Certificate{NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	ca := &x509.Certificate{NotBefore: leaf.NotBefore, NotAfter: time.Now().Add(-time.Minute)}
	q := httptest.NewRequest("GET", "https://example.com/rpc", nil)
	q.TLS.PeerCertificates = []*x509.Certificate{leaf}
	q.TLS.VerifiedChains = [][]*x509.Certificate{{leaf, ca}}
	if (Access{Kind: Public}).allowed(q) {
		t.Fatal("expired CA accepted on existing connection")
	}
}

func TestRateLimit(t *testing.T) {
	var a attempts
	for range 30 {
		if !a.allow("127.0.0.1:5000") {
			t.Fatal("early denial")
		}
	}
	if a.allow("127.0.0.1:5001") || !a.allow("127.0.0.2:5000") {
		t.Fatal("expected per-IP limit")
	}
}

func TestPublicDispatch(t *testing.T) {
	a, err := api.New(nil, api.Identity{}, nil)
	check(t, err)
	s, err := New(&core.Runtime{}, a.Registry, nil, Access{Kind: Public}, nil)
	check(t, err)
	defer s.Close()
	count := 0
	ctx := context.WithValue(t.Context(), sessionKey{}, &session{})
	ctx = context.WithValue(ctx, credentialsKey{}, credentials{"id", func(touch bool) bool {
		if touch {
			count++
		}
		return false
	}})
	if a.Registry.Call(ctx, "daemon.status", map[string]string{"bogus": "field"}, nil) == nil || a.Registry.Call(ctx, "unknown", nil, nil) == nil || count != 0 {
		t.Error("invalid request renewed session")
	}
	if a.Registry.Call(ctx, "daemon.status", nil, nil) == nil {
		t.Error("dispatched after failed touch")
	}
}

func TestPublicRegistryFailsClosed(t *testing.T) {
	r := new(rpckit.Registry)
	check(t, rpckit.Register(r, "core.system.edit", func(context.Context, struct{}) (bool, error) { return true, nil }))
	if s, err := New(&core.Runtime{}, r, nil, Access{Kind: Public}, nil); err == nil {
		s.Close()
		t.Fatal("unclassified method exposed")
	}
}

func TestSettingsRequireExplicitActiveOperator(t *testing.T) {
	control := &Settings{}
	valid := true
	ctx := context.WithValue(t.Context(), credentialsKey{}, credentials{"user_one", func(bool) bool { return valid }})
	for _, grants := range []string{"", "*", "local", "user_one_other"} {
		t.Setenv("TARIBOY_SETTINGS_OPERATORS", grants)
		if control.authorize(ctx) == nil {
			t.Fatalf("granted access for %q", grants)
		}
	}
	t.Setenv("TARIBOY_SETTINGS_OPERATORS", "local,user_one")
	if err := control.authorize(ctx); err != nil {
		t.Fatal(err)
	}
	valid = false
	if control.authorize(ctx) == nil || control.authorize(t.Context()) == nil {
		t.Fatal("missing or revoked identity accepted")
	}
}
