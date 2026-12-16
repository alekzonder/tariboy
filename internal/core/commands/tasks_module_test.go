package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/store"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// These tests serve the Tasks handler in process through the gateway and
// call its operator commands over HTTP.

func commandTasks(private *taskstest.Store, clock func() time.Time) *tasks.Service {
	svc := tasks.NewService(private.DB, "customer", clock)
	svc.SetReader(private.Reader())
	return svc
}

// tasksManifest is the tasks module's manifest as the daemon reads it.
func tasksManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	return tasksModuleManifest(t, tasksmodule.ProcessManifest(version.Version))
}

func tasksModuleManifest(t *testing.T, manifest modproto.Manifest) modulehost.Manifest {
	t.Helper()
	m, err := modulehost.ManifestOf(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	m.State.OperatorDeadlines = bundled.TasksOperatorDeadlines()
	return m
}

// tasksServerConfig is what a tasksServer option sets.
type tasksServerConfig struct {
	ledger tasks.Ledger
}

// tasksServerOption configures tasksServer.
type tasksServerOption func(*tasksServerConfig)

// withTaskUsage reads the AI usage of tasks.activity from the proxy request
// log of st, as the module API serves it to the daemon's module.
func withTaskUsage(st *store.Store) tasksServerOption {
	return func(c *tasksServerConfig) { c.ledger = storeLedger{st: st} }
}

// storeLedger is the Ledger of the task services and the module these tests
// serve without a module API: it answers the usage calls from the stores
// the module API reads (ailimits for the sums, the proxy request log for the
// rows), and registers no limits.
type storeLedger struct{ st *store.Store }

func (storeLedger) SetAILimits(context.Context, []modproto.AILimit) (int, error) { return 0, nil }

func (l storeLedger) AIUsageSum(_ context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error) {
	out := make(map[string]float64, len(sets))
	for _, set := range sets {
		sum, err := ailimits.New(l.st).Sum(label, set.Values)
		if err != nil {
			return nil, err
		}
		out[set.ID] = sum
	}
	return out, nil
}

func (l storeLedger) AIUsageByLabel(_ context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return aiproxy.NewStore(l.st, nil).TaskUsageRows(q)
}

// tasksServer is the API server of BuildRegistry with the tasks module over
// control served through the gateway, with the operator principal of the
// customer "customer". A nil control serves a module without a task service.
func tasksServer(t *testing.T, control tasksmodule.Control, opts ...tasksServerOption) *api.Server {
	t.Helper()
	var cfg tasksServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Control: control, Ledger: cfg.ledger, Log: log})
	reg := BuildRegistry()
	gw := tasksModuleGateway(t, reg, tasksManifest(t), m.Handler())
	server := api.NewServer(reg, &dispatch.Ctx{Log: log})
	server.SetGateway(gw)
	return server
}

func tasksModuleGateway(t *testing.T, reg *dispatch.Registry, manifest modulehost.Manifest, handler http.Handler) *gateway.Gateway {
	t.Helper()
	if _, ok := reg.Group("workflow"); !ok {
		mustGroup(reg, "workflow", "Build and inspect workflow images")
	}
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		return handler, name == tasksmodule.Name
	})
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, nil, nil)
	if err := gw.Activate(manifest); err != nil {
		t.Fatal(err)
	}
	return gw
}

// tasksHTTPServer is tasksServer behind an httptest server.
func tasksHTTPServer(t *testing.T, control tasksmodule.Control, opts ...tasksServerOption) *httptest.Server {
	t.Helper()
	httpServer := httptest.NewServer(tasksServer(t, control, opts...).Handler())
	t.Cleanup(httpServer.Close)
	return httpServer
}

// taskCaller calls a task command by its path over the HTTP route of the
// command, as a client does: path parameters go into the route, the other
// parameters into the query of a GET or DELETE and the JSON body otherwise.
// A failure answer comes back as an api.UserError with its status, code,
// message and details. The result is the decoded JSON of the answer.
func taskCaller(t *testing.T, server *api.Server) func(path string, params registry.Params) (any, error) {
	t.Helper()
	handler := server.Handler()
	routes := map[string]*registry.HTTPRoute{}
	for _, cmd := range tasksmodule.Commands(version.Version) {
		if cmd.HTTP != nil {
			routes[cmd.Path] = &registry.HTTPRoute{Method: cmd.HTTP.Method, Path: cmd.HTTP.Path}
		}
	}
	return func(path string, params registry.Params) (any, error) {
		t.Helper()
		route := routes[path]
		if route == nil {
			t.Fatalf("task command %s has no HTTP route", path)
		}
		if path == "workflow.inspect" && params.String("tag") == "" {
			params["tag"] = "latest"
		}
		req := taskCommandRequest(t, route, params)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return decodeTaskAnswer(t, path, rec)
	}
}

// taskCommandRequest builds the HTTP request of route with params.
func taskCommandRequest(t *testing.T, route *registry.HTTPRoute, params registry.Params) *http.Request {
	t.Helper()
	rest := registry.Params{}
	for k, v := range params {
		rest[k] = v
	}
	target := route.Path
	for k, v := range params {
		placeholder := "{" + k + "}"
		if strings.Contains(target, placeholder) {
			target = strings.ReplaceAll(target, placeholder, url.PathEscape(paramText(t, v)))
			delete(rest, k)
		}
	}
	var body io.Reader
	if route.Method == http.MethodGet || route.Method == http.MethodDelete {
		query := url.Values{}
		for k, v := range rest {
			query.Set(k, paramText(t, v))
		}
		if len(query) > 0 {
			target += "?" + query.Encode()
		}
	} else {
		raw, err := json.Marshal(rest)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(route.Method, target, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// paramText is the text of a scalar parameter in a path or a query.
func paramText(t *testing.T, v any) string {
	t.Helper()
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		return strconv.FormatBool(x)
	}
	t.Fatalf("parameter %v (%T) has no text form", v, v)
	return ""
}

// decodeTaskAnswer reads the envelope of a task command answer.
func decodeTaskAnswer(t *testing.T, path string, rec *httptest.ResponseRecorder) (any, error) {
	t.Helper()
	var env struct {
		OK     bool `json:"ok"`
		Result any  `json:"result"`
		Error  struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s: %v in %d %s", path, err, rec.Code, rec.Body)
	}
	if !env.OK {
		return nil, api.UserError{Status: rec.Code, Code: env.Error.Code, Msg: env.Error.Message, Data: env.Error.Details}
	}
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("%s: status %d with an ok envelope", path, rec.Code)
	}
	return env.Result, nil
}

// decodeInto converts a decoded JSON value into out.
func decodeInto(t *testing.T, value any, out any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}
