package config

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperatorModes(t *testing.T) {
	isolated(t)
	for _, args := range []string{"--access-mode local --listen 0.0.0.0:8000", "--access-mode local --listen 127.0.0.1:8000 --token-file x", "--access-mode secure --listen 0.0.0.0:8000 --admin-listen 0.0.0.0:8001", "--access-mode secure --listen 0.0.0.0:8000 --admin-listen 127.0.0.1:8000", "--access-mode local --auth-recovery", "--auth-recovery", "--access-mode secure", "--access-mode foo"} {
		if _, err := Load(strings.Fields(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	for _, args := range []string{"--access-mode local --listen 127.0.0.1:8000", "--access-mode secure --listen 0.0.0.0:8000 --admin-listen 127.0.0.1:8001", "--listen 127.0.0.1:8000 --token-file private"} {
		if _, err := Load(strings.Fields(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestBaseProtection(t *testing.T) {
	isolated(t)
	c, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := LockBase(c.BaseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err = LockBase(c.BaseDir); err == nil {
		t.Fatal("second lock")
	}
	if err = os.Mkdir(filepath.Join(c.BaseDir, "auth"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(nil); err == nil {
		t.Fatal("downgraded")
	}
	if err = SaveRoot(c, "secret"); err != nil {
		t.Fatal(err)
	}
	if got, err := RootToken(c); got != "secret" || err != nil {
		t.Fatal(err)
	}
}

func TestProof(t *testing.T) {
	isolated(t)
	c := Config{RuntimeDir: t.TempDir()}
	if err := os.Chmod(c.RuntimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	key, err := NewProof(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []bool{false, true} {
		k := key
		if !ok {
			k = []byte("wrong")
		}
		mux := http.NewServeMux()
		mux.Handle("/proof", AdminProof(k))
		mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
			if !ok {
				t.Error("contacted impostor")
			}
			io.WriteString(w, "ok")
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		c.AdminListen = strings.TrimPrefix(srv.URL, "http://")
		cl, err := AdminClient(c)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := cl.Get(srv.URL + "/rpc")
		if (err == nil) != ok {
			t.Fatal(err)
		}
		if resp != nil {
			resp.Body.Close()
		}
		cl.CloseIdleConnections()
	}
}

func TestClientEnvironment(t *testing.T) {
	for _, key := range clientKeys {
		t.Setenv(key, "credential")
	}
	t.Setenv("TARIBOY_BASE_DIR", "keep")
	env := strings.Join(ChildEnv(), "\n")
	if strings.Contains(env, "=credential\n") || !strings.Contains(env, "TARIBOY_BASE_DIR=keep") {
		t.Fatal("unexpected daemon environment")
	}
	ScrubEnv()
	for _, key := range clientKeys {
		if os.Getenv(key) != "" {
			t.Fatalf("%s inherited", key)
		}
	}
}

func TestRootSymlink(t *testing.T) {
	root := isolated(t)
	path := filepath.Join(root, "token")
	if err := os.WriteFile(path, []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+"-link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_ROOT_TOKEN_FILE", path+"-link")
	if _, err := RootToken(Config{}); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestOrigins(t *testing.T) {
	isolated(t)
	for _, tc := range []struct {
		mode, allowed string
	}{
		{"--access-mode local --listen 127.0.0.1:8000", "http://localhost:3000,https://[::1]:4000"},
		{"--listen 127.0.0.1:8000 --token-file private", "http://127.0.0.1:8080"},
		{"--access-mode secure --listen 0.0.0.0:8000 --admin-listen 127.0.0.1:8001", "https://ui.example.org"},
	} {
		args := strings.Fields(tc.mode + " --allowed-origins")
		if _, err := Load(append(args, tc.allowed)); err != nil {
			t.Error(err)
		}
		for _, bad := range []string{"null", "*", "https://*.localhost", "https://user@localhost", "https://localhost/", "https://[localhost]", "https://localhost:1:2", "https://localhost:65536", "https://localhost?", "https://localhost#", "https://localhost,", "http://example.org"} {
			if _, err := Load(append(args, bad)); err == nil {
				t.Errorf("accepted origin %q in %s", bad, tc.mode)
			}
		}
	}
}
