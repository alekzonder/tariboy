package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestTasksCoreAPILifetime(t *testing.T) {
	for _, name := range []string{"unix", "custom", "tcp", "modules-off"} {
		t.Run(name, func(t *testing.T) {
			o := phaseOptions(t)
			o.exeDir = tasksModuleBinaries(t)
			dir := testutil.ShortDir(t)
			o.runtimeDir = filepath.Join(dir, strings.Repeat("r", paths.MaxSockPath-len(dir)-1-len("/modules/tasks.sock")))
			switch name {
			case "custom":
				o.Listen = "unix:" + filepath.Join(dir, "operator.sock")
			case "tcp":
				o.Listen = "tcp:127.0.0.1:0"
				o.AuthTokenFile = filepath.Join(dir, "operator-token")
				if err := os.WriteFile(o.AuthTokenFile, []byte("operator-fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			case "modules-off":
				o.Modules = "off"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var env taskLaunch
			var probes int
			probe := func(phase string) {
				probes++
				callCtx, stop := context.WithTimeout(t.Context(), 2*time.Second)
				defer stop()
				agents, err := modkit.NewClient(env.DaemonSocket, env.Token).Agents(callCtx)
				if err != nil || agents == nil || len(agents) != 0 {
					t.Errorf("%s: expected authenticated empty list, got %d agents, err %v", phase, len(agents), err)
				}
			}
			launches := make(chan taskLaunch, 1)
			o.moduleRunner = taskRunner{before: func(e taskLaunch) {
				checkModuleResponse(t, e.DaemonSocket, e.Token, modproto.APIPrefix+"agents", 200)
				select {
				case launches <- e:
				default:
					t.Error("unexpected relaunch")
				}
			}}
			o.onPrivateAPI = func(api *privateAPI) { env.DaemonSocket = api.listener.Addr().String() }
			o.Ready = func() {
				if o.Modules == "off" {
					select {
					case <-launches:
						t.Error("started Tasks with modules off")
					default:
					}
					cancel()
					return
				}
				select {
				case env = <-launches:
				case <-ctx.Done():
					t.Error("missing launch")
					return
				}
				probe("serving")
				dir := filepath.Dir(env.DaemonSocket)
				if filepath.Dir(dir) != o.runtimeDir || len(env.DaemonSocket) > paths.MaxSockPath {
					t.Errorf("unexpected private socket %s", env.DaemonSocket)
				}
				for path, mode := range map[string]os.FileMode{dir: os.ModeDir | 0700, env.DaemonSocket: os.ModeSocket | 0600} {
					if fi, err := os.Stat(path); err != nil || fi.Mode() != mode {
						t.Errorf("%s: expected mode %v, got %v (%v)", path, mode, fi, err)
					}
				}
				checkModuleResponse(t, env.DaemonSocket, env.Token, "/api/daemon/status", http.StatusNotFound)
				cancel()
			}
			o.onShutdownStep = func(step string) {
				if o.Modules == "off" {
					return
				}
				switch step {
				case "manager":
					probe("after operator close")
				case "module-api":
					checkModuleResponse(t, env.DaemonSocket, env.Token, modproto.APIPrefix+"agents", http.StatusUnauthorized)
				}
			}
			defer isolateTasksDaemon(t, o.BaseDir, o.runtimeDir)()
			if err := Run(ctx, o); err != nil {
				t.Fatal(err)
			}
			if (o.Modules != "off" && probes != 2) || (o.Modules == "off" && probes != 0) {
				t.Fatalf("unexpected probe count %d", probes)
			}
			if _, err := modkit.NewClient(env.DaemonSocket, env.Token).Agents(t.Context()); err == nil {
				t.Error("the private API still answers after shutdown")
			}
			if _, err := os.Stat(filepath.Dir(env.DaemonSocket)); !os.IsNotExist(err) {
				t.Errorf("private directory after shutdown: %v", err)
			}
		})
	}
}

func checkModuleResponse(t *testing.T, socket, token, route string, want int) {
	t.Helper()
	client := unixClient(socket)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://unix"+route, nil)
	if err != nil {
		t.Error(err)
		return
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Error(err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Errorf("%s: status %d, want %d", route, res.StatusCode, want)
	}
}

func TestPrivateAPITokenScope(t *testing.T) {
	t.Parallel()
	tokens := modulehost.NewTokenRegistry(nil)
	dir := testutil.ShortDir(t)
	start := func(registry *modulehost.TokenRegistry) string {
		p, err := startPrivateAPI(dir, moduleapi.New(moduleapi.Config{Tokens: registry}), make(chan error, 1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := p.stop(); err != nil {
				t.Error(err)
			}
		})
		return p.listener.Addr().String()
	}
	one := start(tokens)
	two := start(modulehost.NewTokenRegistry(nil))
	if one == two {
		t.Fatal("listener reused private socket")
	}
	const route = modproto.APIPrefix + "agents"
	checkModuleResponse(t, one, "", route, 401)
	checkModuleResponse(t, one, "invalid", route, 401)
	for _, id := range []modulehost.Identity{
		{Name: "legacy", Protocol: 1, Permissions: []string{modproto.PermAgentsRead}},
		{Name: "restricted", Protocol: 2},
	} {
		token, err := tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		checkModuleResponse(t, one, token, route, 403)
		checkModuleResponse(t, two, token, route, 401)
		tokens.Revoke(token)
		checkModuleResponse(t, one, token, route, 401)
	}
}

func TestPrivateAPIFailure(t *testing.T) {
	for _, phase := range []string{"before-tasks", "before-ready", "after-ready", "tasks-serve"} {
		t.Run(phase, func(t *testing.T) {
			o := phaseOptions(t)
			o.exeDir = tasksModuleBinaries(t)
			o.runtimeDir = testutil.ShortDir(t)
			var p *privateAPI
			var env taskLaunch
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			fail := func() {
				if err := p.listener.Close(); err != nil {
					t.Error(err)
				}
				select {
				case <-p.done:
				case <-ctx.Done():
					t.Error("private server did not exit")
				}
			}
			o.onPrivateAPI = func(api *privateAPI) {
				p = api
				if phase == "before-tasks" {
					fail()
				}
			}
			o.moduleRunner = taskRunner{before: func(e taskLaunch) {
				env = e
				if phase == "before-ready" {
					fail()
				}
			}}
			ready := false
			o.Ready = func() {
				ready = true
				if phase == "after-ready" {
					fail()
				} else {
					cancel()
				}
			}
			if phase == "tasks-serve" {
				path := filepath.Join(o.runtimeDir, "module-sockets", "tasks.sock")
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "keep"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			defer isolateTasksDaemon(t, o.BaseDir, o.runtimeDir)()
			err := Run(ctx, o)
			if phase == "tasks-serve" {
				if err != nil || !ready {
					t.Fatalf("Run = %v, child failure should leave the core ready", err)
				}
			} else if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Run = %v, want private listener error", err)
			}
			if phase == "before-tasks" && env.Socket != "" {
				t.Error("activated Tasks after listener failure")
			}
			if ready != (phase == "after-ready" || phase == "tasks-serve") {
				t.Errorf("Ready = %t", ready)
			}
			if env.Socket != "" && socketAnswers(env.Socket) {
				t.Error("Tasks module still serving")
			}
			if _, err := os.Stat(filepath.Dir(p.listener.Addr().String())); !os.IsNotExist(err) {
				t.Errorf("private directory after failure: %v", err)
			}
		})
	}
}

func TestPrivateAPIJoinsStalledHandler(t *testing.T) {
	t.Parallel()
	started, returned := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Error(err)
		}
		close(started)
		defer close(returned)
		if _, err := io.Copy(io.Discard, r.Body); os.IsTimeout(err) {
			t.Error("shutdown left the handler blocked until its own deadline")
		}
	})
	p, err := startPrivateAPI(testutil.ShortDir(t), handler, make(chan error, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.stop(); err != nil {
			t.Error(err)
		}
		select {
		case <-returned:
		default:
			t.Error("stop returned before the handler finished")
		}
	}()
	conn, err := net.DialTimeout("unix", p.listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: unix\r\nContent-Length: 2\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start")
	}
}

func TestPrivateAPIRestart(t *testing.T) {
	o := phaseOptions(t)
	o.exeDir = tasksModuleBinaries(t)
	o.runtimeDir = testutil.ShortDir(t)
	var old taskLaunch
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		o.moduleRunner = taskRunner{before: func(env taskLaunch) {
			if old.DaemonSocket != "" {
				if env.DaemonSocket == old.DaemonSocket || env.Token == old.Token {
					t.Error("reused the previous private API socket or credential")
				}
				checkModuleResponse(t, env.DaemonSocket, old.Token, modproto.APIPrefix+"agents", 401)
			}
			old = env
		}}
		o.Ready = cancel
		restore := isolateTasksDaemon(t, o.BaseDir, o.runtimeDir)
		err := Run(ctx, o)
		restore()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Dir(old.DaemonSocket)); !os.IsNotExist(err) {
			t.Errorf("private directory after restart: %v", err)
		}
	}
}

func TestPrivateAPIRejectsLongPath(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(testutil.ShortDir(t), strings.Repeat("x", paths.MaxSockPath))
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := startPrivateAPI(dir, http.NotFoundHandler(), make(chan error, 1))
	if err == nil {
		p.stop()
		t.Fatal("started an overlong socket")
	}
	if !strings.Contains(err.Error(), "over the OS limit") {
		t.Errorf("path was not checked before bind: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Errorf("private directory left after failure: %v %v", files, err)
	}
}

type failingCloseListener struct {
	net.Listener
	err error
}

func (l failingCloseListener) Close() error {
	return errors.Join(l.Listener.Close(), l.err)
}

func TestPrivateAPIReportsListenerCloseError(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
	socket := filepath.Join(dir, "api")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("listener close failed")
	p := &privateAPI{
		listener: failingCloseListener{ln, want},
		server:   &http.Server{Handler: http.NotFoundHandler()},
		done:     make(chan struct{}),
	}
	go func() {
		defer close(p.done)
		if err := p.server.Serve(p.listener); err != http.ErrServerClosed {
			t.Errorf("Serve = %v", err)
		}
	}()
	// Shutdown must see the registered listener, even on a slow host.
	checkModuleResponse(t, socket, "", "/", http.StatusNotFound)
	if err := p.stop(); !errors.Is(err, want) {
		t.Errorf("stop = %v, want listener close failure", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("private directory after listener close failure: %v", err)
	}
}

func TestRuntimeEnvironmentPrivateAPI(t *testing.T) {
	// The global profile uses the process environment.
	t.Setenv("BASH_ENV", "")
	t.Setenv("PRIVATE_FIXTURE", "global")
	base, runtime := t.TempDir(), testutil.ShortDir(t)
	st := storetest.Open(t)
	c := &coreParts{st: st, agents: agent.NewStore(st)}
	if err := c.agents.Create(agent.Agent{Name: "alice", Cwd: base, ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := c.agents.SecretSet("alice", "PRIVATE_FIXTURE", "agent"); err != nil {
		t.Fatal(err)
	}
	profile := `echo noise
export PROFILE_FIXTURE="${PRIVATE_FIXTURE:-global}" TARIBOY_MODULE_TOKEN=private
`
	if err := os.WriteFile(filepath.Join(base, "global-agent-shell.sh"), []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	manager := loop.NewManager(loop.ManagerConfig{
		Store: c.agents, AgentsDir: filepath.Join(base, "agents"), RuntimeDir: runtime,
		BaseEnv: []string{"PATH=/usr/bin:/bin"},
	})
	pl := &moduleHostParts{tokens: modulehost.NewTokenRegistry(nil)}
	h := newModuleAPI(t.Context(), c, pl, &moduleParts{gateway: &gateway.Gateway{}}, manager.ModuleRuntime, moduleEnvironment(manager, base), manager, nil, nil, nil, nil)
	p, err := startPrivateAPI(runtime, h, make(chan error, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.stop(); err != nil {
			t.Error(err)
		}
	}()
	socket := p.listener.Addr().String()
	client := unixClient(socket)
	defer client.CloseIdleConnections()
	tok, err := pl.tokens.Mint(modulehost.Identity{Name: "worker", Bundled: true, Protocol: 2,
		Permissions: []string{modproto.PermRuntimeEnvironment, modproto.PermAgentsRead}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body, dir, entry string
		want             int
	}{
		{`{"scope":"global"}`, "", "PROFILE_FIXTURE=global", 200},
		{`{"scope":"agent","agent":"alice"}`, base, "PROFILE_FIXTURE=agent", 200},
		{`{"scope":"global"}`, "", "", 503},
	} {
		if tc.want == 503 {
			h.StopOperations()
			checkModuleResponse(t, socket, tok, modproto.APIPrefix+"agents", 200)
		}
		req, err := http.NewRequestWithContext(t.Context(), "POST", "http://unix"+modproto.APIPrefix+"runtime/environment", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Module-Token", tok)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct{ Result modproto.EnvironmentResponse }
		err = json.NewDecoder(res.Body).Decode(&reply)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.want {
			t.Fatalf("status %d, want valid JSON with status %d", res.StatusCode, tc.want)
		}
		if tc.want == 503 {
			if reply.Result.Data != "" {
				t.Error("got environment after stop")
			}
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(reply.Result.Data)
		fields := strings.Split(string(raw), "\x00")
		if err != nil || fields[0] != tc.dir || !slices.Contains(fields, tc.entry) {
			t.Error("wrong directory or profile exports")
		}
		for _, kv := range fields[1:] {
			k, _, _ := strings.Cut(kv, "=")
			if slices.Contains(modproto.DaemonAccessEnv, k) {
				t.Error("reserved name reached the module")
			}
		}
	}
}
