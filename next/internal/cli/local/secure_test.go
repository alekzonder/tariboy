package local

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/authkit"
)

func TestSecureUpdate(t *testing.T) {
	c := config.Config{Mode: "secure", Listen: "127.0.0.1:8081"}
	c.Proxy.Enabled = true
	c.BaseDir = t.TempDir()
	c.Auth.ServerNames = "localhost"
	if _, err := authkit.Init(c.BaseDir, c.Auth); err != nil {
		t.Fatal(err)
	}
	if err := credentials(c); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveRoot(c, "stale"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_ROOT_TOKEN_FILE", "")
	ctx, err := rootContext(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if checkLaunchToken(ctx, c) == nil {
		t.Fatal("stale root token accepted before launch")
	}
	c.Auth.ServerKey = filepath.Join(c.BaseDir, "missing.key")
	c.Auth.ServerCert = filepath.Join(c.BaseDir, "missing.pem")
	if credentials(c) == nil {
		t.Fatal("missing TLS pair passed preflight")
	}
	c.AuthRecovery = true
	if err := credentials(c); err != nil {
		t.Fatal(err)
	}
	d := managedDaemon{settings: c}
	path := filepath.Join(t.TempDir(), "tariboyd")
	for _, schema := range []string{"0", "1"} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\ntest \"$1\" = --auth-schema || exit 1\necho "+schema+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := d.Compatible(t.Context(), path); (err == nil) != (schema == "1") {
			t.Fatalf("schema %s: %v", schema, err)
		}
	}
}
