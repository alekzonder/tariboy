package transport

import (
	"crypto/tls"
	"crypto/x509"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestIdentityScope(t *testing.T) {
	base := t.TempDir()
	opts := authkit.Options{ServerNames: "127.0.0.1"}
	_, err := authkit.Init(base, opts)
	check(t, err)
	store, err := authkit.Open(base, opts)
	check(t, err)
	defer store.Close()

	app, err := api.New(nil, api.Identity{}, nil)
	check(t, err)
	s, err := New(&core.Runtime{}, app.Registry, nil, Access{Kind: Public, Store: store, InstallationID: "installation"}, nil)
	check(t, err)
	defer s.Close()
	h := httptest.NewUnstartedServer(s)
	h.TLS, err = store.TLS()
	check(t, err)
	h.StartTLS()
	defer h.Close()

	root := authkit.Principal{Root: true}
	var previous string
	for _, user := range []string{"alice", "bob"} {
		account, err := store.Do(root, authkit.Request{Action: "user.create", User: user, Password: "pass"})
		check(t, err)
		data, err := store.Do(root, authkit.Request{Action: "cert.issue", User: user, Name: "device"})
		check(t, err)
		pair := data.(map[string]string)
		cert, err := tls.X509KeyPair([]byte(pair["cert"]), []byte(pair["key"]))
		check(t, err)
		ca := x509.NewCertPool()
		ca.AppendCertsFromPEM([]byte(pair["ca"]))
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca, Certificates: []tls.Certificate{cert}}}}
		defer client.CloseIdleConnections()
		rpc := rpckit.HTTPClient{Client: client, URL: h.URL + "/rpc"}
		const method = "daemon.identity"
		if rpc.Call(t.Context(), method, nil, nil) == nil {
			t.Fatal("accepted a certificate without a session")
		}
		owner := account.(map[string]string)["id"]
		if owner == "" || owner == previous {
			t.Fatal("expected distinct account IDs")
		}
		previous = owner
		want := map[string]string{"installation_id": "installation", "principal_id": owner}
		for range 2 {
			token, err := store.Login(cert.Leaf, user, "pass")
			check(t, err)
			rpc.Header = http.Header{"Authorization": {"Bearer " + token}}
			var got map[string]string
			check(t, rpc.Call(t.Context(), method, nil, &got))
			if !maps.Equal(got, want) {
				t.Fatal("HTTP identity differs from authenticated installation and owner")
			}
			ws, err := rpckit.Dial(t.Context(), "wss"+strings.TrimPrefix(rpc.URL, "https"), client, rpc.Header, nil)
			check(t, err)
			got = nil
			check(t, ws.Call(t.Context(), method, nil, &got))
			if !maps.Equal(got, want) {
				t.Fatal("WebSocket identity differs from authenticated installation and owner")
			}
			p, err := store.Check(cert.Leaf, token, false)
			check(t, err)
			_, err = store.Do(p, authkit.Request{Action: "logout"})
			check(t, err)
			if rpc.Call(t.Context(), method, nil, nil) == nil || ws.Call(t.Context(), method, nil, nil) == nil {
				t.Fatal("accepted a revoked session")
			}
			ws.Close()
		}
	}
}

func TestIdentityScopeAdmin(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		app, err := api.New(nil, api.Identity{}, nil)
		check(t, err)
		s, err := New(&core.Runtime{}, app.Registry, nil, Access{Kind: Admin, Recovery: recovery}, nil)
		check(t, err)
		defer s.Close()
		for _, method := range app.Registry.Methods() {
			if method.Name == "daemon.identity" {
				t.Fatal("identity registered on admin or recovery")
			}
		}
	}
}
