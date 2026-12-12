package commands

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/gateway"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
)

// The task stream of the embedded module keeps the Origin boundary of the
// core's WebSocket routes. On the tokenless listener a foreign browser Origin
// gets 403 forbidden_origin, also with a ?token= the listener never checks; on
// the bearer listener a wrong ?token= gets 401. Neither reaches the module.
// The desktop origin with the daemon token in the query opens the stream.
func TestTasksStreamOriginCheck(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	svc := tasks.NewService(st.DB, "customer", time.Now)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Control: svc, Events: tasks.NewHub(svc), Log: log})
	var calls atomic.Int32
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		m.Handler().ServeHTTP(w, r)
	})
	// The module serves on its own socket, as in the daemon: a stream is
	// proxied to it over the socket.
	sock := filepath.Join(testutil.ShortDir(t), "tasks.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	moduleServer := &http.Server{Handler: counted, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = moduleServer.Serve(ln) }()
	t.Cleanup(func() { _ = moduleServer.Close() })
	reg := BuildRegistry()
	gw := gateway.New(reg, gateway.NewSocketBackend(func(name string) (string, bool) {
		return sock, name == tasksmodule.Name
	}), func() string { return "user:customer" }, log, nil)
	if err := gw.Activate(tasksManifest(t)); err != nil {
		t.Fatal(err)
	}
	server := api.NewServer(reg, &registry.Ctx{Log: log})
	server.SetGateway(gw)
	wsURL := func(h http.Handler) string {
		httpServer := httptest.NewServer(h)
		t.Cleanup(httpServer.Close)
		return "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/tasks/ws"
	}
	tokenless := wsURL(server.Handler())
	url := wsURL(api.AuthMiddleware("sekret", gw.StreamRoute, server.Handler()))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	foreign := &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}

	for _, tc := range []struct {
		url    string
		status int
		code   string
	}{
		{tokenless, http.StatusForbidden, "forbidden_origin"},
		{tokenless + "?token=bogus", http.StatusForbidden, "forbidden_origin"},
		{url, http.StatusUnauthorized, "unauthorized"},
		{url + "?token=bogus", http.StatusUnauthorized, "unauthorized"},
	} {
		_, resp, err := websocket.Dial(ctx, tc.url, foreign)
		if err == nil {
			t.Fatalf("a foreign origin opened %s", tc.url)
		}
		if resp == nil {
			t.Fatalf("%s: no response (%v)", tc.url, err)
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		body, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(body, &env)
		if resp.StatusCode != tc.status || env.Error.Code != tc.code {
			t.Errorf("foreign origin %s = %d %s, want %d %s", tc.url, resp.StatusCode, body, tc.status, tc.code)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("the module was called %d times for a foreign origin", n)
	}

	ws, resp, err := websocket.Dial(ctx, url+"?token=sekret",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"tauri://localhost"}}})
	if err != nil {
		t.Fatalf("desktop origin with the daemon token: %v (response %+v)", err, resp)
	}
	defer ws.CloseNow()
	if resp.StatusCode != http.StatusSwitchingProtocols || calls.Load() != 1 {
		t.Fatalf("desktop origin = %d after %d module calls", resp.StatusCode, calls.Load())
	}
}
