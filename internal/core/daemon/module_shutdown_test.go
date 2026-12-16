package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Stopping the API servers ends a module's 25 s events long poll first, so
// http.Server.Shutdown, which does not cancel handler contexts, does not wait
// for it: the poll is answered and the stop returns within a second.
func TestStopAPIServersEndsModuleLongPoll(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := modevents.New(st)
	tokens := modulehost.NewTokenRegistry(nil)
	token, err := tokens.Mint(modulehost.Identity{
		Name: "fake", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermEventsRead}, Events: []string{modproto.EventAgentCreated},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(commands.BuildRegistry(), &dispatch.Ctx{Store: st, Log: log})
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

func linkTasksBinaries(t *testing.T, src, dst string) {
	t.Helper()
	for _, name := range []string{"tariboy-module-tasks", "tariboy-tasks"} {
		if err := os.Link(filepath.Join(src, name), filepath.Join(dst, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func startOperationDaemon(t *testing.T, ctx context.Context, opts Options, withStores bool) (paths.Paths, *modkit.Client, string, func() error) {
	t.Helper()
	p := paths.Paths{Base: testutil.ShortDir(t), Runtime: testutil.ShortDir(t)}
	storetest.Seed(t, p.DB())
	manifest := strings.Replace(fakeModuleManifest, `"capabilities":`, `"permissions": ["operations.write","stores.workflows.read"], "capabilities":`, 1)
	mod, exeDir := writeBundledFakeModule(t, manifest)
	if withStores {
		installStoresBinary(t, exeDir)
	}
	withTasks := opts.exeDir != ""
	var restorePath func()
	if withTasks {
		restorePath = isolateTasksDaemon(t, p.Base, p.Runtime)
		linkTasksBinaries(t, opts.exeDir, exeDir)
	}
	opts.BaseDir, opts.runtimeDir, opts.exeDir = p.Base, p.Runtime, exeDir
	opts.Listen, opts.LogLevel = "unix", "error"
	done := startDaemon(t, ctx, opts)
	wait := sync.OnceValue(func() error {
		if restorePath != nil {
			defer restorePath()
		}
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			return errors.New("daemon did not shut down")
		}
	})
	t.Cleanup(func() { wait() })
	waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, `"caller":"operator"`)
	if withStores {
		waitAnswer(t, p.Socket(), "GET", "/api/stores", 200, "[]")
	}
	if withTasks {
		waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	}
	token, err := os.ReadFile(mod.token)
	if err != nil {
		t.Fatal(err)
	}
	return p, modkit.NewClient(p.Socket(), string(token)), string(token), wait
}

func openModuleBuild(t *testing.T, client *modkit.Client) *modkit.OperationLease {
	t.Helper()
	// The module outlives the daemon stop signal, so only the server can end the lease.
	lease, err := client.OpenOperation(t.Context(), modproto.OperationCreateRequest{Kind: "workflow.build", Path: "/demo"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close() })
	return lease
}

func finishModuleBuild(t *testing.T, lease *modkit.OperationLease) modproto.Operation {
	t.Helper()
	reply, err := lease.Finish(t.Context(), modproto.OperationFinishRequest{WorkflowResult: &modproto.WorkflowImageBuildResult{
		Name: "demo", Version: "1", Digest: "abc", Tags: []string{"latest"}, Created: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return reply.Operation
}

func TestModuleOperationDaemon(t *testing.T) {
	t.Parallel()
	p, client, _, _ := startOperationDaemon(t, t.Context(), Options{}, false)
	lease := openModuleBuild(t, client)
	started := lease.Started.Operation
	path := fmt.Sprintf("/api/operations/%d", started.ID)
	get := func(route string, out any) {
		t.Helper()
		code, body := unixCall(t, p.Socket(), "GET", route, "")
		env := struct{ Result any }{out}
		if code != 200 || json.Unmarshal([]byte(body), &env) != nil {
			t.Fatalf("GET %s = %d %s", route, code, body)
		}
	}
	var running modproto.Operation
	get(path, &running)
	if running.Status != operations.StatusRunning || !reflect.DeepEqual(running, started) {
		t.Fatalf("running = %+v, want %+v", running, started)
	}
	const line = "published demo 100%"
	if err := lease.Append(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	var log commands.OperationLog
	get(path+"/log", &log)
	if log.ID != started.ID || log.Finished || !strings.Contains(log.Content, line) {
		t.Fatalf("log = %+v", log)
	}
	finished := finishModuleBuild(t, lease)
	var got modproto.Operation
	get(path, &got)
	if got.Status != operations.StatusSucceeded || !reflect.DeepEqual(got, finished) {
		t.Fatalf("finished = %+v, want %+v", got, finished)
	}
}

func TestModuleOperationShutdown(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cancel", "listener failure"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var opts Options
			var wantErr error
			fail := make(chan struct{})
			if name == "listener failure" {
				wantErr = errors.New("web listener broke")
				opts = failWebListener(t, ctx, fail, wantErr)
			}
			p, client, _, wait := startOperationDaemon(t, ctx, opts, false)
			finished := finishModuleBuild(t, openModuleBuild(t, client))
			lease := openModuleBuild(t, client)
			if wantErr != nil {
				close(fail)
			} else {
				cancel()
			}
			select {
			case <-lease.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("module lease blocked API shutdown")
			}
			if err := wait(); !errors.Is(err, wantErr) {
				t.Fatalf("Run = %v, want %v", err, wantErr)
			}
			st, err := store.Open(p.DB())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			ops := operations.Store{DB: st.DB}
			rec, ok, err := ops.Get(lease.Started.Operation.ID)
			if err != nil || !ok || rec.Status != operations.StatusInterrupted || rec.FinishedAt == "" {
				t.Fatalf("interrupted operation = %+v, %v, %v", rec, ok, err)
			}
			rec, ok, err = ops.Get(finished.ID)
			if err != nil || !ok || !reflect.DeepEqual(operations.View(rec), finished) {
				t.Fatalf("completed operation = %+v, %v, %v, want %+v", rec, ok, err, finished)
			}
		})
	}
}

func failWebListener(t *testing.T, ctx context.Context, fail <-chan struct{}, wantErr error) Options {
	t.Helper()
	var opts Options
	opts.HTTPAddr = freeLoopbackAddr(t)
	opts.serveHook = func(name string, serve func() error) func() error {
		if name != "web" {
			return serve
		}
		return func() error {
			select {
			case <-fail:
				return wantErr
			case <-ctx.Done():
				return nil
			}
		}
	}
	return opts
}

func TestModuleWorkflowSource(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fail := make(chan struct{})
	wantErr := errors.New("web listener broke")
	p, _, token, wait := startOperationDaemon(t, ctx, failWebListener(t, ctx, fail, wantErr), true)
	root := t.TempDir()
	dir := filepath.Join(root, "workflows", "demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if status, body := unixCall(t, p.Socket(), "POST", "/api/stores", fmt.Sprintf(`{"name":"team","source":%q}`, root)); status != 200 {
		t.Fatalf("add store: %d %s", status, body)
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p.Socket())
	}, ExpectContinueTimeout: time.Second}}
	defer client.CloseIdleConnections()
	request := func(ctx context.Context) *http.Request {
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://unix"+modproto.APIPrefix+"stores/workflow-source", strings.NewReader(`{"selector":"team/demo"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		return req
	}
	resp, err := client.Do(request(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env struct {
		Result modproto.WorkflowSourceResponse
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&env) != nil || env.Result.Path != dir {
		t.Fatalf("opening source = %d", resp.StatusCode)
	}
	// 100 Continue proves the server started reading the second request.
	// The catalog wait may still be ahead when the listener fails.
	reading := make(chan struct{})
	trace := &httptrace.ClientTrace{Got100Continue: func() { close(reading) }}
	req := request(httptrace.WithClientTrace(ctx, trace))
	req.Header.Set("Expect", "100-continue")
	second := make(chan int, 1)
	go func() {
		r, err := client.Do(req)
		if err != nil {
			second <- 0
			return
		}
		r.Body.Close()
		second <- r.StatusCode
	}()
	select {
	case <-reading:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not start second request")
	}
	start := time.Now()
	close(fail)
	if code := <-second; code != 503 {
		t.Fatalf("second request = %d", code)
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	if err := wait(); !errors.Is(err, wantErr) || time.Since(start) >= 10*time.Second || ctx.Err() != nil {
		t.Fatalf("shutdown took %v, err %v", time.Since(start), err)
	}
}
