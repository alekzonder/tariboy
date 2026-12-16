package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/modtest"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func TestManifest(t *testing.T) {
	m, _ := echo()
	mf := m.FullManifest()
	api := mf.API
	if mf.ProtocolVersion != 2 || mf.Name != "echo" || mf.Exec != "echo" || len(mf.Permissions) != 0 {
		t.Fatalf("manifest: %+v", mf)
	}
	if len(api.Commands) != 1 || api.Commands[0].Path != "echo.say" || api.Commands[0].ResultSchema == nil {
		t.Fatalf("commands: %+v", api.Commands)
	}
	tool := protocol.AgentRoute{Method: "GET", Path: "/tools/echo", Capability: "echo"}
	if len(mf.Capabilities) != 1 || mf.Capabilities[0] != "echo" || len(api.AgentRoutes) != 1 || api.AgentRoutes[0] != tool {
		t.Fatalf("agent routes: %+v", api.AgentRoutes)
	}
	if len(api.ServiceRoutes) != 1 || api.ServiceRoutes[0].Name != "echo.last" || api.ServiceRoutes[0].RequestSchema == nil || api.ServiceRoutes[0].ResultSchema == nil {
		t.Fatalf("services: %+v", api.ServiceRoutes)
	}
}

func TestEcho(t *testing.T) {
	m, start := echo()
	host := modtest.New(t, m)
	if err := start(t.Context(), host.Env); err != nil {
		t.Fatal(err)
	}
	check(t, host.Handler, "POST", "/services/echo.last", "{}", 404, "", "not_found")
	check(t, host.Handler, "POST", "/commands/echo.say", `{"params":{"text":"hello"}}`, 200, "hello", "")
	check(t, host.Handler, "POST", "/commands/echo.say", `{"params":{"text":42}}`, 400, "", "bad_param")
	check(t, host.Handler, "GET", "/tools/echo?text=world", "", 200, "world", "")
	check(t, host.Handler, "GET", "/tools/echo", "", 400, "", "missing_param")
	m, start = echo()
	if err := start(t.Context(), host.Env); err != nil {
		t.Fatal(err)
	}
	check(t, m.Handler(), "POST", "/services/echo.last", "{}", 200, "hello", "")
	check(t, m.Handler(), "POST", "/services/echo.last", "[", 400, "", "bad_request")
}

func check(t *testing.T, h http.Handler, method, path, body string, status int, text, code string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var got struct {
		OK     bool
		Result EchoResult
		Error  struct{ Code string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status || got.OK != (status == 200) || got.Result.Text != text || got.Error.Code != code {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
}

func TestNoAgentsPermission(t *testing.T) {
	m, _ := echo()
	host := modtest.New(t, m)
	_, err := host.Env.Core.Agents(t.Context())
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != 403 || ce.Code != "permission_denied" {
		t.Fatalf("Agents: %v", err)
	}
}
