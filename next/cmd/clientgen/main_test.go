package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFiles(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "sample")
	if err := os.Mkdir(dest, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dest, "client.ts")
	if err := os.WriteFile(file, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if writeFiles(dir, "ts", map[string][]byte{"sample": []byte("bad")}) == nil {
		t.Fatal("overwrote user file")
	}
	if err := os.Symlink(dest, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if writeFiles(dir, "go", map[string][]byte{"escape": []byte("bad")}) == nil {
		t.Fatal("followed symlink")
	}
}

func TestDownloadCredentialsRequireMatchingTarget(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("Authorization")))
	}))
	defer s.Close()
	t.Setenv("TARIBOY_TOKEN", "test-token")
	t.Setenv("TARIBOY_CLIENT_CERT", "")
	t.Setenv("TARIBOY_CLIENT_KEY", "")
	t.Setenv("TARIBOY_CA_CERT", "")
	for target, want := range map[string]string{s.URL + "/prefix/openrpc.json": "Bearer test-token", s.URL + "/pre": "", "": ""} {
		t.Setenv("TARIBOY_CONTRACT_URL", target)
		b, err := read(s.URL + "/prefix/openrpc.json")
		if err != nil || string(b) != want {
			t.Fatalf("incorrect credential scope for %s: %v", target, err)
		}
	}
}
