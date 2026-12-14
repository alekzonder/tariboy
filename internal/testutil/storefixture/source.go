// Package storefixture serves real Stores requests over a temporary Unix socket.
// Only the host's process selection and source pin are simulated.
package storefixture

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	catalog "github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/internal/testutil"
)

type Fixture struct {
	*Host
	Catalog  *catalog.Catalog
	Provider *storesource.Provider
}

// New opens an isolated module database and serves its private source routes.
func New(t *testing.T, baseDir string, wrap func(http.Handler) http.Handler) *Fixture {
	t.Helper()
	plugins := filepath.Join(baseDir, "plugins")
	dir := filepath.Join(plugins, "stores", "workdir")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := catalogdb.OpenDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c := catalog.New(db, dir, nil)
	mux := http.NewServeMux()
	stores.SourceRoutes(c, plugins)(mux)
	var h http.Handler = mux
	if wrap != nil {
		h = wrap(h)
	}
	host := Serve(t, h)
	return &Fixture{Host: host, Catalog: c, Provider: storesource.New(host)}
}

type Host struct {
	Socket string
	life   context.Context
	stop   context.CancelFunc
}

// Serve runs h until test cleanup. Stop revokes existing pins and refuses new ones.
func Serve(t *testing.T, h http.Handler) *Host {
	t.Helper()
	socket := filepath.Join(testutil.ShortDir(t), "stores.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	life, stop := context.WithCancel(t.Context())
	server := &http.Server{Handler: h}
	go server.Serve(ln)
	t.Cleanup(func() { stop(); server.Close() })
	return &Host{socket, life, stop}
}

func (h *Host) Stop() { h.stop() }

func (h *Host) PinStoreSource(ctx context.Context) (storesource.Pin, bool) {
	if h.life.Err() != nil {
		return nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.life, cancel)
	return &pin{h, ctx, func() { stop(); cancel() }}, true
}

type pin struct {
	host   *Host
	ctx    context.Context
	cancel context.CancelFunc
}

func (p *pin) Context() context.Context { return p.ctx }
func (p *pin) Alive() bool              { return p.ctx.Err() == nil && p.host.life.Err() == nil }
func (p *pin) Release()                 { p.cancel() }
func (p *pin) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", p.host.Socket)
}
