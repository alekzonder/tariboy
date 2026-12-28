package core_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestRegistryCredentials(t *testing.T) {
	const host = "registry.example.com"
	const secret = "test-registry-token"
	var leaked atomic.Bool
	server := registry.New()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if r.Host != host && ok {
			leaked.Store(true)
		}
		if !ok || user != "operator" || pw != secret {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, secret, http.StatusUnauthorized)
			return
		}
		server.ServeHTTP(w, r)
	}))
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	old := remote.DefaultTransport
	remote.DefaultTransport = tr
	defer func() { remote.DefaultTransport = old; tr.CloseIdleConnections() }()
	ctx := t.Context()
	opts := core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	open := func() *core.Runtime {
		r, err := core.Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	defer func() { r.Close() }()
	for _, bad := range []string{"", "127.0.0.1:1234", "https://example.com", "foo/bar", "user@registry.example.com"} {
		if err := r.Images.RegistryLogin(ctx, bad, "operator", secret); err == nil {
			t.Fatal(bad)
		}
	}
	if err := r.Images.RegistryLogin(ctx, strings.ToUpper(host), "operator", secret); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(opts.BaseDir, "registry")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	info, err := files[0].Info()
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if err := r.Images.RegistryLogin(ctx, host, "operator", "wrong"); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal(err)
	}
	r.Close()
	r = open()
	built, err := r.Images.Build(project(t, "role"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	const ref = host + "/team/demo:v1"
	if _, err = r.Images.Push(ctx, "demo", ref); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Images.Pull(ctx, host+":8443/team/demo:v1"); err == nil || leaked.Load() {
		t.Fatal("credentials crossed port boundary")
	}
	pulled, err := r.Images.Pull(ctx, ref)
	if err != nil || pulled.Digest != built.Digest {
		t.Fatal(pulled, err)
	}
	if _, err = r.Images.Pull(ctx, host+"/team/demo@sha256:"+built.Digest); err != nil {
		t.Fatal(err)
	}
	if err = r.Images.RegistryLogout(host); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r = open()
	if _, err = r.Images.Pull(ctx, ref); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal(err)
	}
	a, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: ref, Harness: "stub", PermissionMode: "default"})
	if err != nil || a.Digest != built.Digest {
		t.Fatal(a, err)
	}
}
