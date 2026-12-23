package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/authkit"
)

func TestContextSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	run := func(command string, success bool) string {
		t.Helper()
		var b bytes.Buffer
		err := Run(t.Context(), strings.Fields("--json "+command), strings.NewReader(""), &b, &b)
		if (err == nil) != success || strings.Contains(b.String(), "PRIVATE") || err != nil && strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal(command, b.String(), err)
		}
		return b.String()
	}
	run("context use root", true)
	if !strings.Contains(run("context show", true), "root") {
		t.Fatal("missing saved choice")
	}
	t.Setenv("TARIBOY_CONTEXT", "missing")
	run("context show", false)
	if !strings.Contains(run("--context local context show", true), "local") {
		t.Fatal("flag did not override env")
	}
	run("context delete ../root", false)
	run("--context missing daemon start", false)
	t.Setenv("TARIBOY_URL", "https://PRIVATE@localhost")
	run("--context root agent list", false)
	run("context use ../x", false)
	run("cert csr --out "+home+"/csr", true)
	st, err := os.Stat(home + "/csr/client.key")
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	run("cert csr --out "+home+"/csr", false)
}

func TestOfflineRootToken(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "root-token-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_BASE_DIR", home+"/base")
	t.Setenv("TARIBOY_RUNTIME_DIR", home+"/run")
	t.Setenv("TARIBOY_ROOT_TOKEN_FILE", "")
	var out, diag bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		diag.Reset()
		return Run(t.Context(), append([]string{"--json", "--access-mode=secure", "--listen=127.0.0.1:8081", "--admin-listen=127.0.0.1:8082", "--server-names=localhost"}, args...), nil, &out, &diag)
	}
	if err := run("auth", "init", "--save-root-token"); err != nil {
		t.Fatal(err)
	}
	path := home + "/base/auth/root.token"
	old, err := config.ReadToken(path)
	if err != nil || old == "" || strings.Contains(out.String()+diag.String(), old) || strings.TrimSpace(out.String()) != `{"saved":true}` {
		t.Fatal("expected a privately saved token without terminal disclosure", err)
	}
	lock, err := config.LockBase(home + "/base")
	if err != nil {
		t.Fatal(err)
	}
	err = run("auth", "root-token", "reset")
	lock.Close()
	if err == nil || !strings.Contains(err.Error(), "auth_locked") {
		t.Fatal("reset with an active owner", err)
	}
	if got, err := config.ReadToken(path); err != nil || got != old {
		t.Fatal("changed the locked token", err)
	}
	if err := run("auth", "root-token", "reset"); err != nil {
		t.Fatal(err)
	}
	var result struct{ Token string }
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Token == "" || result.Token == old || !strings.Contains(diag.String(), "Discard") || strings.Contains(diag.String(), result.Token) {
		t.Fatal("missing replacement token or incorrect reset warning")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stale saved token", err)
	}
}

func TestAccessInputs(t *testing.T) {
	for _, tc := range []struct{ action, user, input, current string }{
		{"login", "", "alice\nsecret\n", ""},
		{"login", "alice", "secret\n", ""},
		{"password.change", "alice", "old\nsecret\n", "old"},
	} {
		r := authkit.Request{Action: tc.action, User: tc.user}
		if err := readInputs(&r, strings.NewReader(tc.input), io.Discard, ""); err != nil || r.User != "alice" || r.Current != tc.current || r.Password != "secret" {
			t.Errorf("%s input mismatch: %v", tc.action, err)
		}
	}
	for _, in := range []io.Reader{nil, strings.NewReader("alice\n")} {
		if err := readInputs(&authkit.Request{Action: "login"}, in, io.Discard, ""); err == nil {
			t.Error("accepted missing password")
		}
	}
	path := t.TempDir() + "/request"
	for _, size := range []int{120 << 10, 120<<10 + 1} {
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0600); err != nil {
			t.Fatal(err)
		}
		r := authkit.Request{Action: "cert.sign"}
		err := readInputs(&r, nil, io.Discard, path)
		if size == 120<<10 && (err != nil || len(r.PEM) != size) || size > 120<<10 && (err == nil || r.PEM != "") {
			t.Errorf("size %d: %v", size, err)
		}
	}
}

func TestIssueCertificateFiles(t *testing.T) {
	t.Setenv("TARIBOY_ROOT_TOKEN_FILE", "")
	c := config.Config{Context: "root", BaseDir: t.TempDir(), RuntimeDir: t.TempDir() + "/run"}
	if err := config.SaveRoot(c, "test"); err != nil {
		t.Fatal(err)
	}
	key, err := config.NewProof(c)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/proof", config.AdminProof(key))
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		io.WriteString(w, `{"id":"cert_1","cert":"leaf","key":"private","ca":"issuer"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c.AdminListen = srv.Listener.Addr().String()
	for _, action := range []string{"cert.issue", "cert.sign"} {
		dir := t.TempDir() + "/client"
		var out bytes.Buffer
		if err := issue(t.Context(), c, authkit.Request{Action: action}, dir, json.NewEncoder(&out).Encode); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "cert_1") || strings.Contains(out.String(), "private") {
			t.Fatal("unexpected issuance response")
		}
		for name, want := range map[string]string{"client.pem": "leaf", "client.key": "private", "ca.pem": "issuer"} {
			path := dir + "/" + name
			b, err := os.ReadFile(path)
			if action == "cert.sign" && name == "client.key" {
				if !os.IsNotExist(err) {
					t.Fatal("saved a server key for client-side signing")
				}
				continue
			}
			if err != nil || string(b) != want {
				t.Fatal(name, err)
			}
			if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
				t.Fatal(name, st, err)
			}
		}
	}
}
