package daemon

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/commands"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Stopping the API servers ends a module's 25 s events long poll first, so
// http.Server.Shutdown, which does not cancel handler contexts, does not wait
// for it: the poll is answered and the stop returns within a second.
func TestStopAPIServersEndsModuleLongPoll(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := modevents.New(st)
	tokens := plugins.NewTokenRegistry(nil)
	token, err := tokens.Mint(plugins.Identity{
		Name: "fake", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermEventsRead}, Events: []string{modproto.EventAgentCreated},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(commands.BuildRegistry(), &registry.Ctx{Store: st, Log: log})
	srv.SetModuleAPI(moduleapi.New(moduleapi.Config{Tokens: tokens, Events: events, Log: log}))
	sock := filepath.Join(testutil.ShortDir(t), "api.sock")
	serve, err := srv.BindUnix(sock)
	if err != nil {
		t.Fatal(err)
	}
	go serve()

	answered := make(chan int, 1)
	go func() {
		c := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		}}
		req, _ := http.NewRequest("GET", "http://unix/api/module/v1/events?wait_s=25", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := c.Do(req)
		if err != nil {
			answered <- 0
			return
		}
		resp.Body.Close()
		answered <- resp.StatusCode
	}()
	select {
	case code := <-answered:
		t.Fatalf("poll answered %d before the stop", code)
	case <-time.After(500 * time.Millisecond): // the poll is waiting in the handler
	}

	start := time.Now()
	if err := stopAPIServers(srv, events, 10*time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("stop took %v with a module long poll open", d)
	}
	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Fatalf("poll answered %d, want 200", code)
		}
	case <-time.After(time.Second):
		t.Fatal("poll not answered after the stop")
	}
}
