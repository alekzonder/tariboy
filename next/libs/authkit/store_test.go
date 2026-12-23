package authkit

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

var root = Principal{Root: true}

func TestAccess(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost,127.0.0.1"}
	secret := must(Init(base, o))
	if _, err := Init(base, o); err == nil {
		t.Fatal("reinitialized")
	}
	s := must(Open(base, o))
	defer s.Close()
	if !s.Root(secret) || s.Root("") {
		t.Fatal("root")
	}
	do := func(p Principal, r Request) map[string]string {
		result := must(s.Do(p, r))
		var m map[string]string
		if err := json.Unmarshal(must(json.Marshal(result)), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	issue := func(user, name string) (*x509.Certificate, string) {
		c := do(root, Request{Action: "cert.issue", User: user, Name: name})
		b, _ := pem.Decode([]byte(c["cert"]))
		return must(x509.ParseCertificate(b.Bytes)), c["id"]
	}
	for _, u := range []string{"alice", "bob"} {
		do(root, Request{Action: "user.create", User: u, Password: "pass"})
	}
	a, id := issue("alice", "one")
	a2, _ := issue("alice", "two")
	b, _ := issue("bob", "one")
	if _, err := s.Login(a, "alice", "bad"); err == nil {
		t.Fatal("wrong password")
	}
	if _, err := s.Login(a, "bob", "pass"); err == nil {
		t.Fatal("wrong cert")
	}
	at := must(s.Login(a, "alice", "pass"))
	bt := must(s.Login(b, "bob", "pass"))
	denied := func(c *x509.Certificate, tok string) {
		t.Helper()
		if _, err := s.Check(c, tok, false); err == nil {
			t.Fatal("access permitted")
		}
	}
	denied(a, bt)
	alice := must(s.Check(a, at, true))
	if !strings.HasPrefix(alice.credential, "sess_") || !strings.HasPrefix(at, "session_") {
		t.Fatal("invalid session ID or secret prefix")
	}
	if _, err := s.Do(alice, Request{Action: "user.list"}); err == nil {
		t.Fatal("user admin")
	}
	do(alice, Request{Action: "cert.revoke", ID: id})
	denied(a, at)
	if _, err := s.Do(alice, Request{Action: "token.create", Name: "revoked"}); err == nil {
		t.Fatal("stale principal after certificate revocation")
	}
	alice = must(s.Check(a2, at, false))
	token := do(alice, Request{Action: "token.create", Name: "first"})["token"]
	never := do(alice, Request{Action: "token.create", Name: "second", TTL: "never"})["token"]
	do(alice, Request{Action: "logout"})
	denied(a2, at)
	at = must(s.Login(a2, "alice", "pass"))
	now := time.Now()
	s.now = func() time.Time { return now }
	const day = 24 * time.Hour
	now = now.Add(6 * day)
	must(s.Check(a2, at, true))
	now = now.Add(day)
	denied(b, bt)
	for range 4 {
		now = now.Add(5 * day)
		must(s.Check(a2, at, true))
	}
	now = now.Add(3 * day)
	denied(a2, at)
	must(s.Check(a2, token, false))
	now = now.Add(60 * day)
	denied(a2, token)
	must(s.Check(a2, never, false))
	do(root, Request{Action: "user.delete", User: "alice"})
	do(root, Request{Action: "user.create", User: "alice", Password: "new"})
	denied(a2, never)
}

func TestCertificates(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost", CALife: time.Hour}
	first := must(Init(base, o))
	second := must(Reset(base))
	s := must(Open(base, o))
	defer s.Close()
	if s.Root(first) || !s.Root(second) {
		t.Fatal("root reset")
	}
	must(s.Do(root, Request{Action: "user.create", User: "alice", Password: "pass"}))
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(csr *x509.CertificateRequest) error {
		raw := must(x509.CreateCertificateRequest(rand.Reader, csr, key))
		_, err := s.Do(root, Request{Action: "cert.sign", User: "alice", Name: "signed", PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: raw}))})
		return err
	}
	if sign(&x509.CertificateRequest{DNSNames: []string{"attacker"}}) == nil {
		t.Fatal("CSR extension")
	}
	if err = sign(&x509.CertificateRequest{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(2 * time.Hour)
	s.now = func() time.Time { return now }
	if _, err = s.TLS(); err == nil {
		t.Fatal("expired CA")
	}
	must(s.Do(root, Request{Action: "ca.rotate"}))
	must(s.Do(root, Request{Action: "server.renew"}))
	must(s.TLS())
}

func TestExternal(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	issuer := must(Open(base, o))
	defer issuer.Close()
	must(issuer.Do(root, Request{Action: "user.create", User: "external", Password: "pass"}))
	pair := must(issuer.Do(root, Request{Action: "cert.issue", User: "external", Name: "external"})).(map[string]string)
	b, _ := pem.Decode([]byte(pair["cert"]))
	leaf := must(x509.ParseCertificate(b.Bytes))
	other := t.TempDir()
	ca := filepath.Join(other, "client.pem")
	if err := os.WriteFile(ca, []byte(pair["ca"]), 0600); err != nil {
		t.Fatal(err)
	}
	o.ClientCA = ca
	o.ServerCert = filepath.Join(base, "auth", "server-private.pem")
	o.ServerKey = o.ServerCert
	must(Init(other, o))
	s := must(Open(other, o))
	defer s.Close()
	verify := must(s.TLS()).VerifyConnection
	check := func() error { return verify(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}) }
	if check() == nil {
		t.Fatal("unregistered")
	}
	must(s.Do(root, Request{Action: "user.create", User: "local", Password: "pass"}))
	r := Request{Action: "cert.import", User: "local", Name: "device", PEM: pair["cert"]}
	id := must(s.Do(root, r)).(map[string]string)["id"]
	if err := check(); err != nil {
		t.Fatal(err)
	}
	session := must(s.Login(leaf, "local", "pass"))
	p := must(s.Check(leaf, session, true))
	token := must(s.Do(p, Request{Action: "token.create", Name: "svc"})).(map[string]string)["token"]
	api := must(s.Check(leaf, token, false))
	if _, err := s.Do(api, Request{Action: "token.create", Name: "other"}); err == nil {
		t.Fatal("token minted from token")
	}
	must(s.Do(root, Request{Action: "user.reset-password", User: "local", Password: "next"}))
	if _, err := s.Check(leaf, session, false); err == nil {
		t.Fatal("session survived reset")
	}
	if _, err := s.Do(p, Request{Action: "token.create", Name: "other"}); err == nil {
		t.Fatal("stale principal after reset")
	}
	must(s.Check(leaf, token, false))
	must(s.Do(root, Request{Action: "cert.revoke", ID: id}))
	if check() == nil {
		t.Fatal("revoked")
	}
	if _, err := s.Do(root, r); err == nil {
		t.Fatal("reregistered revoked cert")
	}
}

func TestRootCannotCreateTokenWithoutUser(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	_, err := s.Do(Principal{ID: "root", Root: true}, Request{Action: "token.create", Name: "bad"})
	if err != ErrDenied {
		t.Fatal(err)
	}
}

func TestRejectInvalidClientCA(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	cert := must(s.TLS()).Certificates[0].Leaf
	s.o.ClientCA = filepath.Join(base, "client.pem")
	if err := os.WriteFile(s.o.ClientCA, []byte(encode("CERTIFICATE", cert.Raw)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TLS(); err == nil {
		t.Fatal("accepted non-CA certificate as client CA")
	}
}

func TestPasswordChange(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	must(s.Do(root, Request{Action: "user.create", User: "alice", Password: "pass"}))
	cert := must(s.Do(root, Request{Action: "cert.issue", User: "alice", Name: "device"})).(map[string]string)
	block, _ := pem.Decode([]byte(cert["cert"]))
	leaf := must(x509.ParseCertificate(block.Bytes))
	token := must(s.Login(leaf, "alice", "pass"))
	p := must(s.Check(leaf, token, false))
	r := Request{Action: "password.change", Current: "wrong", Password: "next"}
	if _, err := s.Do(p, r); err == nil {
		t.Fatal("changed with wrong current password")
	}
	r.Current = "pass"
	must(s.Do(p, r))
	if _, err := s.Check(leaf, token, false); err == nil {
		t.Fatal("session survived change")
	}
	must(s.Login(leaf, "alice", "next"))
	for range 6 {
		if _, err := s.Login(leaf, "alice", "wrong"); err != ErrDenied {
			t.Fatal(err)
		}
	}
	if _, err := s.Login(leaf, "alice", "wrong"); err != ErrLimited {
		t.Fatal(err)
	}
}

func TestConcurrentRevoke(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	must(s.Do(root, Request{Action: "user.create", User: "alice", Password: "pass"}))
	pair := must(s.Do(root, Request{Action: "cert.issue", User: "alice", Name: "device"})).(map[string]string)
	block, _ := pem.Decode([]byte(pair["cert"]))
	leaf := must(x509.ParseCertificate(block.Bytes))
	api := must(s.Do(root, Request{Action: "token.create", Name: "build", User: "alice", TTL: "1h"})).(map[string]string)
	token := api["token"]
	p := must(s.Check(leaf, token, false))
	if !strings.HasPrefix(p.ID, "user_") || !strings.HasPrefix(pair["id"], "cert_") || !strings.HasPrefix(api["id"], "tok_") {
		t.Fatal("missing user, certificate or token ID prefix")
	}
	for _, action := range []string{"cert.list", "token.list"} {
		list := must(s.Do(p, Request{Action: action})).([]map[string]string)
		if len(list) != 1 || list[0]["id"] == "" || list[0]["token"] != "" || list[0]["key"] != "" || list[0]["hash"] != "" {
			t.Fatal("invalid credential list")
		}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _, _ = s.Check(leaf, token, true) })
	}
	must(s.Do(root, Request{Action: "token.revoke", ID: api["id"]}))
	wg.Wait()
	if _, err := s.Check(leaf, token, false); err == nil {
		t.Fatal("revocation lost")
	}
}

func TestFailedRotationKeepsCerts(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	must(s.Do(root, Request{Action: "user.create", User: "alice", Password: "pass"}))
	pair := must(s.Do(root, Request{Action: "cert.issue", User: "alice", Name: "device"})).(map[string]string)
	block, _ := pem.Decode([]byte(pair["cert"]))
	leaf := must(x509.ParseCertificate(block.Bytes))
	token := must(s.Login(leaf, "alice", "pass"))
	path := filepath.Join(s.dir, "ca-private.pem")
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(root, Request{Action: "ca.rotate"}); err == nil {
		t.Fatal("published over directory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".bak", path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Check(leaf, token, false); err != nil {
		t.Fatal("failed rotation revoked certificate")
	}
	must(s.Do(root, Request{Action: "ca.rotate"}))
	if _, err := s.Check(leaf, token, false); err == nil {
		t.Fatal("successful rotation retained certificate")
	}
}

func TestMigrateAuth(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	secret := must(Init(base, o))
	s := must(Open(base, o))
	must(s.Do(root, Request{Action: "user.create", User: "alice", Password: "pass"}))
	pair := must(s.Do(root, Request{Action: "cert.issue", User: "alice", Name: "device"})).(map[string]string)
	block, _ := pem.Decode([]byte(pair["cert"]))
	leaf := must(x509.ParseCertificate(block.Bytes))
	token := must(s.Login(leaf, "alice", "pass"))
	// Before Goose, settings.version was the only schema marker.
	must(s.db.Exec("DROP TABLE IF EXISTS goose_db_version"))
	s.Close()

	s = must(Open(base, o))
	defer s.Close()
	if !s.Root(secret) {
		t.Fatal("lost root credential")
	}
	must(s.Check(leaf, token, false))
	var applied int
	if err := s.db.QueryRow("SELECT count(*) FROM goose_db_version WHERE version_id=1 AND is_applied").Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("initial migration applied %d times: %v", applied, err)
	}
	must(s.db.Exec("INSERT INTO goose_db_version(version_id, is_applied) VALUES (99999999999999, 1)"))
	if future, err := Open(base, o); err == nil {
		future.Close()
		t.Fatal("accepted newer auth database")
	}
}

func TestRejectIncompleteAuth(t *testing.T) {
	base := t.TempDir()
	o := Options{ServerNames: "localhost"}
	must(Init(base, o))
	s := must(Open(base, o))
	defer s.Close()
	must(s.db.Exec("DROP TABLE IF EXISTS goose_db_version"))
	must(s.db.Exec("DROP TABLE certs"))
	if broken, err := Open(base, o); err == nil {
		broken.Close()
		t.Fatal("accepted incomplete auth database")
	}
}

func TestPrincipalJSONOmitsPrivateCredentials(t *testing.T) {
	p := Principal{ID: "user_1", User: "alice", credential: "private-token", cert: &x509.Certificate{Raw: []byte("private-cert")}, session: true}
	public := Principal{ID: p.ID, User: p.User}
	if a, b := string(must(json.Marshal(p))), string(must(json.Marshal(public))); a != b || !strings.Contains(a, "alice") {
		t.Fatal("private fields changed principal JSON or user missing")
	}
	if got := string(must(json.Marshal(Options{ServerNames: "localhost"}))); got != `{"server_names":"localhost"}` {
		t.Fatal(got)
	}
}
