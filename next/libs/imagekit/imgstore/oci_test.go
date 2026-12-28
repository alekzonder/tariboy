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

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
	"github.com/google/go-containerregistry/pkg/authn"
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
	if _, err = a.Push(ctx, "demo:dev", repo+":dev"); err == nil {
		t.Fatal("Docker credentials authorized push")
	}
	a.RegistryAuth = func(h string) (authn.Authenticator, error) {
		if h != host {
			t.Fatal(h)
		}
		return &authn.Basic{Username: "operator", Password: secret}, nil
	}
	b.RegistryAuth = a.RegistryAuth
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

func TestCachedRequiresSnapshotAndLayers(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	d, _, err := s.PublishOCI(t.Context(), image(t, "one"), []string{"latest"}, "./source", "fp", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Cached(t.Context(), d) || s.Cached(t.Context(), "missing") {
		t.Fatal("bad cache hit")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.Cached(ctx, d) {
		t.Fatal("ignored cancellation")
	}
	m, _, err := s.metadata(d)
	if err != nil || len(m.Layers) == 0 {
		t.Fatal(m, err)
	}
	if err := os.Remove(s.blob(m.Layers[0].Digest.Hex)); err != nil {
		t.Fatal(err)
	}
	if s.Cached(t.Context(), d) {
		t.Fatal("snapshot without a layer was reused")
	}
}

func TestInheritedImageReusesParentAndRepairsSnapshot(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	ctx := t.Context()
	parent, _, err := s.PublishOCI(ctx, image(t, "first"), []string{"base"}, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	child := image(t, "second")
	d, _, err := s.PublishOCI(ctx, child, []string{"latest"}, "", "", parent, false)
	if err != nil {
		t.Fatal(err)
	}
	base, _, err := s.metadata(parent)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := s.metadata(d)
	if err != nil || len(m.Layers) != len(base.Layers)+1 || m.Layers[0].Digest != base.Layers[0].Digest {
		t.Fatal(m, err)
	}
	if err := os.Chmod(filepath.Join(s.SnapshotDir(d), "manifest.json"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.Cached(ctx, d) {
		t.Fatal("reused writable snapshot")
	}
	again, _, err := s.PublishOCI(ctx, child, []string{"latest"}, "", "", parent, true)
	if err != nil || again != d || !s.Cached(ctx, d) {
		t.Fatal(again, d, err)
	}
	for digest, want := range map[string]string{parent: "first", d: "second"} {
		got, err := s.OpenReference("sha256:" + digest)
		if err != nil {
			t.Fatal(err)
		}
		r, err := got.Renderer()
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Render(); got != want+"\n\n" {
			t.Fatal(got)
		}
	}
}

func TestImportRejectsDamagedLayoutWithoutMovingTag(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	img := image(t, "first")
	if _, err := s.Publish("demo", img, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	newStore := Store{Dir: t.TempDir()}
	if _, err := newStore.Publish("demo", image(t, "new"), []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := newStore.Export(Ref{"demo", "latest"}, &buf); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"oci-layout", "unexpected"},
		{"1.0.0", "9.0.0"},
		{"demo:latest", "bad!:latest"},
		{`"architecture":"amd64"`, `"architecture":"other"`},
	} {
		data := bytes.Replace(buf.Bytes(), []byte(change[0]), []byte(change[1]), 1)
		if bytes.Equal(data, buf.Bytes()) {
			t.Fatalf("missing fixture field %q", change[0])
		}
		if _, err := s.Import(bytes.NewReader(data), true); err == nil {
			t.Fatalf("accepted damaged layout after replacing %q", change[0])
		}
	}
	if got, err := s.OpenReference("demo"); err != nil || got.Manifest.Digest != img.Manifest.Digest {
		t.Fatal(got.Manifest, err)
	}
}

func TestDeltaReplacesChangedTreesAndReusesUnchangedOnes(t *testing.T) {
	makeImage := func(digest string) archive.Image {
		return archive.Image{
			Manifest: archive.Manifest{
				Skills: []skill.Metadata{{ArchiveRoot: "skills/demo", TreeSHA256: digest}},
				MCP:    []archive.MCPServer{{ArchiveRoot: "mcp/echo", TreeSHA256: digest}},
			},
			Members: []archive.Member{{Name: "skills/demo/SKILL.md"}, {Name: "mcp/echo/run"}, {Name: "manifest.json"}},
		}
	}
	base := makeImage("old")
	if same := delta(base, base); len(same[0])+len(same[1])+len(same[2]) != 0 {
		t.Fatal(same)
	}
	got := delta(base, makeImage("new"))
	for i, root := range []string{"skills/demo", "mcp/echo"} {
		if len(got[i]) != 2 || got[i][0].Name != root+"/.wh..wh..opq" || got[i][1].Name != base.Members[i].Name {
			t.Fatal(got[i])
		}
	}
}

func TestRegistryRequiresQualifiedReferenceAndExplicitPushTag(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, ref := range []string{"demo", "registry.example.test/../demo:tag", "registry.example.test/team/demo:tag@sha256:" + strings.Repeat("1", 64)} {
		if _, err := remoteRef(ref); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	if _, err := s.Push(t.Context(), "missing", "registry.example.test/team/demo"); err == nil || !strings.Contains(err.Error(), "with tag") {
		t.Fatal(err)
	}
}
