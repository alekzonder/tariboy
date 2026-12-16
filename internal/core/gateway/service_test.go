package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const testService = "test.echo"

type servicePayload struct {
	Value string `json:"value"`
}

type serviceBackendFunc func(string, *http.Request) (*http.Response, error)

func (f serviceBackendFunc) Do(module string, r *http.Request) (*http.Response, error) {
	return f(module, r)
}

func serviceModule(name string) *modkit.Module {
	return &modkit.Module{Name: name, Version: "1.0.0", Services: []modkit.Service{
		modkit.ServiceOf(testService, "Echo service", func(_ context.Context, in servicePayload) (servicePayload, error) {
			return servicePayload{Value: name + ": " + in.Value}, nil
		}),
	}}
}

func serviceManifest(t *testing.T, module *modkit.Module) modulehost.Manifest {
	t.Helper()
	m, err := modulehost.ManifestOf(module.FullManifest())
	must(t, err)
	return m
}

func serviceGateway(t *testing.T, backend Backend) *Gateway {
	t.Helper()
	g := New(dispatch.New(), backend, func() string { return testPrincipal }, nil, nil)
	must(t, g.Activate(serviceManifest(t, serviceModule("one"))))
	return g
}

func TestCallServiceDispatchAndIdentity(t *testing.T) {
	t.Parallel()
	send := NewHandlerBackend(func(name string) (http.Handler, bool) {
		return serviceModule(name).Handler(), true
	})
	backend := serviceBackendFunc(func(module string, r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.Host != moduleHost || r.URL.Path != "/services/"+testService ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s, headers %v", r.Method, r.URL, r.Header)
		}
		caller, principal, agent, iter := modkit.Identity(r)
		if caller != "core" || principal != "" || agent != "" || iter != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("forwarded identity headers = %v", r.Header)
		}
		if r.GetBody != nil {
			t.Error("POST body can be replayed")
		}
		return send.Do(module, r)
	})
	g := serviceGateway(t, backend)
	must(t, g.Activate(serviceManifest(t, serviceModule("two"))))
	for _, module := range []string{"one", "two"} {
		var out servicePayload
		must(t, g.CallService(t.Context(), module, testService, servicePayload{Value: "hello"}, &out))
		if want := module + ": hello"; out.Value != want {
			t.Errorf("call %s = %q, want %q", module, out.Value, want)
		}
	}
	if g.ServeGateway(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/services/"+testService, nil)) {
		t.Fatal("service route is exposed via the operator gateway")
	}
}

func requireServiceUnavailable(t *testing.T, err error, module string) {
	t.Helper()
	var se *modproto.ServiceError
	if !modproto.IsModuleUnavailable(err) || !errors.As(err, &se) ||
		se.Msg != "module "+module+" is unavailable" || se.Data != nil {
		t.Fatalf("call error = %#v, want 503 module_unavailable for %q", err, module)
	}
}

func TestCallServiceUnavailable(t *testing.T) {
	t.Parallel()
	var attempts int
	down := NewSocketBackend(func(module string) (string, bool) {
		attempts++
		return "", false
	})
	g := serviceGateway(t, down)
	if g.ServiceTimeout != 30*time.Second {
		t.Errorf("ServiceTimeout = %v", g.ServiceTimeout)
	}
	requireServiceUnavailable(t, g.CallService(t.Context(), "missing", testService, nil, nil), "missing")
	requireServiceUnavailable(t, g.CallService(t.Context(), "one", "missing.route", nil, nil), "one")
	if attempts != 0 {
		t.Fatalf("contacted backend for an undeclared route %d times", attempts)
	}
	requireServiceUnavailable(t, g.CallService(t.Context(), "one", testService, nil, nil), "one")
	if attempts != 1 {
		t.Fatalf("down module attempted %d calls, want one", attempts)
	}
}

func TestCallServiceDialFailure(t *testing.T) {
	t.Parallel()
	socket := filepath.Join(testutil.ShortDir(t), "missing.sock")
	g := serviceGateway(t, NewSocketBackend(func(string) (string, bool) { return socket, true }))
	requireServiceUnavailable(t, g.CallService(t.Context(), "one", testService, nil, nil), "one")
}

func TestCallServiceMalformedHTTPOverSocket(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, response string
	}{
		{"status line", "HTTP/1.1 broken status\r\n\r\n"},
		{"header", "HTTP/1.1 503 Service Unavailable\r\nBroken Header\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Errorf("read request: %v", err)
					return
				}
				conn, rw, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Errorf("hijack module connection: %v", err)
					return
				}
				defer conn.Close()
				_, _ = rw.WriteString(tc.response)
				if err := rw.Flush(); err != nil {
					t.Errorf("write module response: %v", err)
				}
			}))
			g := serviceGateway(t, NewSocketBackend(func(string) (string, bool) { return sock, true }))
			err := g.CallService(t.Context(), "one", testService, nil, nil)
			rec := httptest.NewRecorder()
			api.WriteError(rec, nil, "test", err)
			if err == nil || modproto.IsModuleUnavailable(err) || rec.Code != http.StatusInternalServerError {
				t.Errorf("malformed HTTP response = %v, public status = %d", err, rec.Code)
			}
		})
	}
}

func TestCallServiceTimeout(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"headers", "body"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			writeHeaders := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			backend := NewHandlerBackend(func(string) (http.Handler, bool) {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if phase == "body" {
						w.WriteHeader(http.StatusOK)
						close(writeHeaders)
						<-release
						return
					}
					<-r.Context().Done()
				}), true
			})
			g := serviceGateway(t, backend)
			g.ServiceTimeout = 250 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- g.CallService(ctx, "one", testService, nil, new(servicePayload)) }()
			select {
			case err := <-done:
				requireServiceUnavailable(t, err, "one")
				if phase == "body" {
					select {
					case <-writeHeaders:
					default:
						t.Fatal("response headers were never sent")
					}
				}
			case <-ctx.Done():
				t.Fatal("service exceeded its whole-response deadline")
			}
		})
	}
}

func TestCallServiceActivationDuringIO(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"deactivate", "replace"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{})
			release := make(chan struct{})
			backend := NewHandlerBackend(func(string) (http.Handler, bool) {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					close(started)
					select {
					case <-release:
						modkit.WriteOK(w, servicePayload{Value: "initial"})
					case <-r.Context().Done():
					}
				}), true
			})
			g := serviceGateway(t, backend)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var out servicePayload
			done := make(chan error, 1)
			go func() { done <- g.CallService(ctx, "one", testService, nil, &out) }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("service never reached backend")
			}
			replacement := serviceModule("one")
			replacement.Services = nil
			manifest := serviceManifest(t, replacement)
			changed := make(chan error, 1)
			go func() {
				if action == "deactivate" {
					g.Deactivate("one")
					changed <- nil
					return
				}
				changed <- g.Activate(manifest)
			}()
			select {
			case err := <-changed:
				must(t, err)
			case <-ctx.Done():
				t.Fatal("module activation blocked on service I/O")
			}
			requireServiceUnavailable(t, g.CallService(ctx, "one", testService, nil, nil), "one")
			close(release)
			must(t, <-done)
			if out.Value != "initial" {
				t.Errorf("in-flight service result = %q", out.Value)
			}
		})
	}
}

func TestCallServiceTypedError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusConflict, "revision_conflict"},
		{http.StatusInternalServerError, modproto.CodeModuleUnavailable},
		{http.StatusServiceUnavailable, modproto.CodeModuleUnavailable},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()
			backend := serviceBackendFunc(func(string, *http.Request) (*http.Response, error) {
				body := `{"ok":false,"error":{"code":"` + tc.code + `","message":"","details":{"current":"abc","revision":9007199254740993}}}`
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			g := serviceGateway(t, backend)
			err := g.CallService(t.Context(), "one", testService, nil, nil)
			var se *modproto.ServiceError
			if !errors.As(err, &se) || se.Status != tc.status || se.Code != tc.code ||
				se.Msg != "" || se.Data["current"] != "abc" || modproto.IsModuleUnavailable(err) != (tc.status == http.StatusServiceUnavailable) {
				t.Fatalf("typed error = %#v", err)
			}
			rec := httptest.NewRecorder()
			api.WriteError(rec, nil, "test", err)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"revision":9007199254740993`) {
				t.Errorf("public error details lost precision: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCallServiceProtocolErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"empty", "", 200},
		{"invalid status", `{"ok":false,"error":{"code":"invalid","message":"invalid"}}`, 0},
		{"partial success", `{"ok":true,"result":{"value":"partial"}}`, http.StatusPartialContent},
		{"invalid UTF-8 result", `{"ok":true,"result":{"value":"` + "\xff" + `"}}`, 200},
		{"missing ok", `{"result":{}}`, 200},
		{"wrong ok", `{"ok":false,"result":{}}`, 200},
		{"missing result", `{"ok":true}`, 200},
		{"null result", `{"ok":true,"result":null}`, 200},
		{"bad result type", `{"ok":true,"result":{"value":true}}`, 200},
		{"both fields", `{"ok":true,"result":{},"error":null}`, 200},
		{"trailing data", `{"ok":true,"result":{}} []`, 200},
		{"success on error", `{"ok":true,"result":{}}`, 503},
		{"missing error", `{"ok":false}`, 503},
		{"missing code", `{"ok":false,"error":{"message":"down"}}`, 503},
		{"missing message", `{"ok":false,"error":{"code":"module_unavailable"}}`, 503},
		{"invalid details", `{"ok":false,"error":{"code":"module_unavailable","message":"down","details":[]}}`, 503},
		{"oversized error", `{"ok":false,"error":{"code":"module_unavailable","message":"down"}}` + strings.Repeat(" ", 64<<10), 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backend := serviceBackendFunc(func(string, *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			g := serviceGateway(t, backend)
			err := g.CallService(t.Context(), "one", testService, nil, new(servicePayload))
			if err == nil || modproto.IsModuleUnavailable(err) {
				t.Fatalf("invalid response error = %v", err)
			}
			if _, _, _, _, ok := api.ErrorResponse(err); ok {
				t.Errorf("invalid response is classified as public error: %v", err)
			}
		})
	}
}

func TestCallServiceTruncatedBody(t *testing.T) {
	t.Parallel()
	g := serviceGateway(t, serviceBackendFunc(func(string, *http.Request) (*http.Response, error) {
		raw := strings.NewReader(`{"ok":false,"error":{"code":"module_unavailable"`)
		body := io.NopCloser(io.MultiReader(raw, iotest.ErrReader(io.ErrUnexpectedEOF)))
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: body}, nil
	}))
	err := g.CallService(t.Context(), "one", testService, nil, nil)
	if err == nil || modproto.IsModuleUnavailable(err) {
		t.Errorf("truncated response error = %v", err)
	}
}

func TestReadServiceBodySizeLimit(t *testing.T) {
	t.Parallel()
	const limit = 16
	for _, contentLength := range []int64{-1, limit + 1} {
		resp := &http.Response{ContentLength: contentLength, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", limit+1)))}
		_, err := readServiceBody(t.Context(), resp, limit)
		if err == nil || modproto.IsModuleUnavailable(err) {
			t.Errorf("oversized response (Content-Length %d) error = %v", contentLength, err)
		}
	}
	resp := &http.Response{ContentLength: limit, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", limit)))}
	raw, err := readServiceBody(t.Context(), resp, limit)
	if err != nil || len(raw) != limit {
		t.Errorf("response at limit size = %d, error = %v", len(raw), err)
	}
}

func TestCallServiceRejectsOversizedRequest(t *testing.T) {
	t.Parallel()
	g := serviceGateway(t, serviceBackendFunc(func(string, *http.Request) (*http.Response, error) {
		t.Error("oversized request reached backend")
		return nil, errors.New("unexpected backend call")
	}))
	err := g.CallService(t.Context(), "one", testService, servicePayload{Value: strings.Repeat("x", 16<<20)}, nil)
	if err == nil || modproto.IsModuleUnavailable(err) {
		t.Fatalf("oversized request error = %v", err)
	}
}

func TestCallServiceOverModuleSocket(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	sock := filepath.Join(testutil.ShortDir(t), "mod.sock")
	listening := make(chan struct{})
	done := make(chan error, 1)
	module := serviceModule("one")
	workdir := t.TempDir()
	go func() {
		done <- modkit.Serve(ctx, module, nil, modkit.ServeConfig{
			Socket: sock, Workdir: workdir, OnListening: func() { close(listening) },
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("modkit.Serve: %v", err)
		}
	})
	if !testutil.WaitFor(5*time.Second, func() bool {
		select {
		case <-listening:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("modkit.Serve did not start listening")
	}
	g := serviceGateway(t, NewSocketBackend(func(string) (string, bool) { return sock, true }))
	var out servicePayload
	must(t, g.CallService(t.Context(), module.Name, testService, servicePayload{Value: "hello"}, &out))
	if out.Value != "one: hello" {
		t.Errorf("socket call = %#v", out)
	}
}

func TestCallModuleService(t *testing.T) {
	t.Parallel()
	var attempts int
	shared := serviceModule("two")
	shared.Services[0].ModuleCallable = true
	send := NewHandlerBackend(func(name string) (http.Handler, bool) {
		return serviceModule(name).Handler(), true
	})
	backend := serviceBackendFunc(func(module string, r *http.Request) (*http.Response, error) {
		attempts++
		want := "module:assessments"
		if module == "one" {
			want = "core"
		}
		caller, principal, agent, iter := modkit.Identity(r)
		if caller != want || principal != "" || agent != "" || iter != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Module-Token") != "" {
			t.Errorf("service identity headers = %v, want only caller %q", r.Header, want)
		}
		if r.GetBody != nil {
			t.Error("POST body can be replayed")
		}
		return send.Do(module, r)
	})
	g := serviceGateway(t, backend)
	must(t, g.Activate(serviceManifest(t, shared)))
	ctx := t.Context()
	call := func(module, name string, out *servicePayload) error {
		return g.CallModuleService(ctx, "assessments", module, name, servicePayload{Value: "hello"}, out)
	}
	requireServiceUnavailable(t, call("missing", testService, nil), "missing")
	requireServiceUnavailable(t, call("two", "missing.route", nil), "two")
	requireServiceUnavailable(t, call("one", testService, nil), "one")
	if attempts != 0 {
		t.Fatalf("contacted backend for a missing or private route %d times", attempts)
	}
	var out servicePayload
	must(t, call("two", testService, &out))
	if attempts != 1 || out.Value != "two: hello" {
		t.Fatalf("shared service = %#v in %d attempts", out, attempts)
	}
	must(t, g.CallService(ctx, "one", testService, servicePayload{Value: "hello"}, &out))
	if attempts != 2 || out.Value != "one: hello" {
		t.Fatalf("private service = %#v in %d total attempts", out, attempts)
	}
}

func (f serviceBackendFunc) doPublic(module string, r *http.Request, current func() bool) (*http.Response, error) {
	if !current() {
		return nil, modproto.ModuleUnavailable(module)
	}
	return f(module, r)
}

func setupGateway(t *testing.T, backend Backend) *Gateway {
	t.Helper()
	g := serviceGateway(t, backend)
	m := serviceModule("stores")
	m.Services[0].Name = storeproto.CatalogReadService
	m.Services = append(m.Services, m.Services[0])
	m.Services[1].Name = storeproto.CatalogAddService
	mf := serviceManifest(t, m)
	mf.State.TrustedService, mf.State.ServiceLife = true, make(chan struct{})
	must(t, g.Activate(mf))
	g.ServiceTimeout = 5 * time.Millisecond
	return g
}

func TestStoreSetupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := setupGateway(t, serviceBackendFunc(func(_ string, r *http.Request) (*http.Response, error) {
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(10 * time.Millisecond):
			}
			body := `{"ok":true,"result":{"name":"tariboy"}}`
			if r.URL.Path == "/services/catalog.read" {
				in, err := io.ReadAll(r.Body)
				must(t, err)
				if string(in) != `{"setup":true}` {
					t.Errorf("setup read = %s", in)
				}
				body = `{"ok":true,"result":{"registrations":[{"name":"tariboy","source":"test"}]}}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var read storeproto.CatalogReadResult
		err := g.CallBundledService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &read)
		must(t, err)
		var added storeproto.Registration
		err = g.CallBundledService(ctx, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{Name: "tariboy"}, &added)
		must(t, err)
		if len(read.Registrations) != 1 || read.Registrations[0].Name != "tariboy" || added.Name != "tariboy" {
			t.Fatal(read, added)
		}
		requireServiceUnavailable(t, g.CallService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{}, nil), "stores")
		requireServiceUnavailable(t, g.CallBundledService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{}, nil), "stores")
		requireServiceUnavailable(t, g.CallService(ctx, "one", testService, nil, nil), "one")
		for _, name := range []string{storeproto.CatalogReadService, storeproto.CatalogAddService} {
			requireServiceUnavailable(t, g.CallModuleService(ctx, "tasks", "stores", name, nil, nil), "stores")
		}
		short, stop := context.WithTimeout(ctx, time.Millisecond)
		defer stop()
		requireServiceUnavailable(t, g.CallBundledService(short, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &read), "stores")
		cancel()
		if err := g.CallBundledService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &storeproto.CatalogReadResult{}); !errors.Is(err, context.Canceled) {
			t.Errorf("cancel read: %v", err)
		}
		if err := g.CallBundledService(ctx, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{}, &storeproto.Registration{}); !errors.Is(err, context.Canceled) {
			t.Errorf("cancel add: %v", err)
		}
	})
}

func TestStoreSetupTransport(t *testing.T) {
	attempts := 0
	var reply *http.Response
	g := setupGateway(t, serviceBackendFunc(func(_ string, r *http.Request) (*http.Response, error) {
		attempts++
		if r.GetBody != nil {
			t.Error("replayable mutation")
		}
		if reply == nil {
			return nil, io.ErrUnexpectedEOF
		}
		return reply, nil
	}))
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := g.CallBundledService(cancelled, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{}, &storeproto.Registration{}); !errors.Is(err, context.Canceled) || attempts != 0 {
		t.Fatalf("cancelled mutation = %v, attempts %d", err, attempts)
	}
	err := g.CallBundledService(ctx, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{Source: strings.Repeat("x", modproto.MaxServiceRequestBody)}, &storeproto.Registration{})
	if err == nil || attempts != 0 {
		t.Fatalf("oversized request = %v, attempts %d", err, attempts)
	}
	err = g.CallBundledService(ctx, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{}, &storeproto.Registration{})
	requireServiceUnavailable(t, err, "stores")
	if attempts != 1 {
		t.Errorf("lost add acknowledgement: %d attempts", attempts)
	}
	for _, size := range []int64{-1, modproto.MaxServiceResponseBody + 1} {
		reply = &http.Response{StatusCode: 200, ContentLength: size, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{}} {}`))}
		err := g.CallBundledService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &storeproto.CatalogReadResult{})
		if err == nil || modproto.IsModuleUnavailable(err) || (size > 0 && !strings.Contains(err.Error(), "exceeds")) {
			t.Errorf("body size %d: %v", size, err)
		}
	}
	reply = &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error":{"code":"store_exists","message":"duplicate"}}`))}
	err = g.CallBundledService(ctx, "stores", storeproto.CatalogAddService, storeproto.CatalogAddRequest{}, &storeproto.Registration{})
	var se *modproto.ServiceError
	if !errors.As(err, &se) || se.Code != "store_exists" || se.Msg != "duplicate" || se.Status != 409 {
		t.Fatalf("duplicate: %v", err)
	}
	g.Deactivate("stores")
	err = g.CallBundledService(ctx, "stores", storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: true}, &storeproto.CatalogReadResult{})
	requireServiceUnavailable(t, err, "stores")
}

func TestPublicService(t *testing.T) {
	m := serviceModule("data")
	m.Services[0].Public = true
	shared := serviceModule("shared")
	shared.Services[0].ModuleCallable = true
	var calls int
	g := serviceGateway(t, NewHandlerBackend(func(name string) (http.Handler, bool) {
		calls++
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if caller, _, _, _ := modkit.Identity(r); caller != "module:consumer" {
				t.Errorf("caller %q", caller)
			}
			m.Handler().ServeHTTP(w, r)
		}), true
	}))
	must(t, g.Activate(serviceManifest(t, m)))
	must(t, g.Activate(serviceManifest(t, shared)))
	var out servicePayload
	for _, target := range []string{"one", "shared"} {
		requireServiceUnavailable(t, g.CallPublicService(t.Context(), "consumer", target, testService, servicePayload{}, &out), target)
	}
	must(t, g.CallPublicService(t.Context(), "consumer", "data", testService, servicePayload{}, &out))
	if calls != 1 {
		t.Fatalf("backend calls %d", calls)
	}
}

func TestPublicServiceReplacementDuringResolution(t *testing.T) {
	sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("replacement received request for previous public service")
		modkit.WriteOK(w, servicePayload{})
	}))
	resolving, resume := make(chan struct{}), make(chan struct{})
	g := serviceGateway(t, NewSocketBackend(func(string) (string, bool) {
		close(resolving)
		<-resume
		return sock, true
	}))
	provider := serviceModule("data")
	provider.Services[0].Public = true
	must(t, g.Activate(serviceManifest(t, provider)))
	result := make(chan error, 1)
	go func() {
		result <- g.CallPublicService(t.Context(), "consumer", "data", testService, servicePayload{}, &servicePayload{})
	}()
	select {
	case <-resolving:
	case <-time.After(time.Second):
		t.Fatal("socket was not resolved")
	}
	must(t, g.Activate(serviceManifest(t, serviceModule("data"))))
	close(resume)
	requireServiceUnavailable(t, <-result, "data")
}

func TestBundledServiceRequiresSameVerifiedLife(t *testing.T) {
	life := make(chan struct{})
	calls := 0
	g := serviceGateway(t, NewHandlerBackend(func(name string) (http.Handler, bool) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			close(life)
			serviceModule(name).Handler().ServeHTTP(w, r)
		}), true
	}))
	m := serviceManifest(t, serviceModule("one"))
	m.State.ServiceLife = life
	must(t, g.Activate(m))
	call := func() error {
		return g.CallBundledService(t.Context(), "one", testService, servicePayload{}, &servicePayload{})
	}
	requireServiceUnavailable(t, call(), "one")
	if calls != 0 {
		t.Fatal("sent to unverified provider")
	}
	m.State.TrustedService = true
	must(t, g.Activate(m))
	requireServiceUnavailable(t, call(), "one")
	requireServiceUnavailable(t, call(), "one")
	if calls != 1 {
		t.Fatalf("calls = %d, want one before withdrawal", calls)
	}
}
