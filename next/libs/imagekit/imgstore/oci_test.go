package imgstore

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestOCIRegistryRoundTrip(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	ref := strings.TrimPrefix(srv.URL, "http://") + "/team/dev:v1"
	a, b := Store{Dir: t.TempDir()}, Store{Dir: t.TempDir()}
	ctx := context.Background()
	d, _, err := a.PublishOCI(ctx, image(t, "one"), []string{"dev"}, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Push(ctx, "demo:dev", ref); err != nil {
		t.Fatal(err)
	}
	got, err := b.Pull(ctx, ref)
	if err != nil || got.Manifest.Digest != d {
		t.Fatal(got.Manifest, err)
	}
	before, err := os.Stat(b.SnapshotDir(d))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Pull(ctx, ref); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(b.SnapshotDir(d))
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("snapshot replaced")
	}
	var buf bytes.Buffer
	r, err := ParseRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Export(r, &buf); err != nil {
		t.Fatal(err)
	}
	c := Store{Dir: t.TempDir()}
	if imported, err := c.Import(&buf, false); err != nil || imported.Manifest.Digest != d {
		t.Fatal(imported.Manifest, err)
	}
}
func TestConcurrentPublish(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, _, err := s.PublishOCI(context.Background(), image(t, "same"), []string{"latest"}, "", "", "", false)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := s.OpenReference("demo"); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryCredentialsAndDigest(t *testing.T) {
	const host = "registry.example.com"
	const secret = "private-test-token"
	server := registry.New()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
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
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKER_CONFIG", home)
	t.Setenv("REGISTRY_AUTH_FILE", "")
	t.Setenv("XDG_RUNTIME_DIR", home)
	a, b := Store{Dir: t.TempDir()}, Store{Dir: t.TempDir()}
	ctx := context.Background()
	d, _, err := a.PublishOCI(ctx, image(t, "first"), []string{"dev"}, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	repo := host + "/test/agent"
	if _, err = a.Push(ctx, "demo:dev", repo+":dev"); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("expected redacted authentication error", err)
	}
	data := `{"auths":{"` + host + `":{"auth":"` + base64.StdEncoding.EncodeToString([]byte("operator:"+secret)) + `"}}}`
	if err = os.WriteFile(filepath.Join(home, "config.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Push(ctx, "demo:dev", repo+":dev"); err != nil {
		t.Fatal(err)
	}
	got, err := b.Pull(ctx, repo+"@sha256:"+d)
	if err != nil || got.Manifest.Digest != d {
		t.Fatal(got.Manifest, err)
	}
	if _, err = b.OpenReference(repo + ":latest"); !errors.Is(err, ErrNotFound) {
		t.Fatal("digest pull changed latest", err)
	}
}

func TestInvalidLayer(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "tariboy/skills/../other", Mode: 0600, Typeflag: tar.TypeReg},
		{Name: "tariboy/skills/mail/.wh..wh..opq", Size: 1, Mode: 0600, Typeflag: tar.TypeReg},
		{Name: "tariboy/skills/mail/x", Mode: 0600, Typeflag: tar.TypeSymlink},
		{Name: "tariboy/skills/y", Mode: 04700, Typeflag: tar.TypeReg},
		{Name: "/outside", Mode: 0600, Typeflag: tar.TypeReg},
	} {
		if checkEntry(&h) == nil {
			t.Fatal(h)
		}
	}
	s := Store{Dir: t.TempDir()}
	ctx := context.Background()
	old, _, err := s.PublishOCI(ctx, image(t, "first"), []string{"latest"}, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	bad := image(t, "second")
	bad.Members[2].Body = []byte("tampered")
	if _, _, err = s.PublishOCI(ctx, bad, []string{"latest"}, "", "", "", false); err == nil {
		t.Fatal("accepted corrupt layer")
	}
	got, err := s.OpenReference("demo")
	if err != nil || got.Manifest.Digest != old {
		t.Fatal("tag moved", err)
	}
}

func TestRejectUnexpectedSnapshotDirectory(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	d, _, err := s.PublishOCI(context.Background(), image(t, "first"), []string{"latest"}, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(s.SnapshotDir(d), "extra"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenReference("demo"); err == nil {
		t.Fatal("unexpected directory accepted")
	}
}

func TestPushCanceledWhileResolving(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Push(ctx, "demo", "registry.example.com/group/demo:dev"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRegistryRefusesDowngrade(t *testing.T) {
	var contacted atomic.Bool
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted.Store(true) }))
	defer plain.Close()
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer tls.Close()
	tr := tls.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "registry.example.com:443" {
			addr = tls.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	old := remote.DefaultTransport
	remote.DefaultTransport = tr
	defer func() { remote.DefaultTransport = old; tr.CloseIdleConnections() }()
	_, err := (Store{Dir: t.TempDir()}).Pull(context.Background(), "registry.example.com/demo:dev")
	if err == nil || contacted.Load() {
		t.Fatal("followed insecure registry redirect", err)
	}
}
