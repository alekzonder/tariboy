package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestWorkflowRouteTemplatesAppearInOpenAPIAndBindPathParameters(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	for _, route := range []dispatch.Command{
		{
			Path: "test.workflow.get", Summary: "Get workflow", CLIHidden: true,
			Args:         []registry.Arg{{Name: "version", Type: registry.Int, Required: true, Help: "Version"}, {Name: "verbose", Type: registry.Bool, Help: "Verbose view"}},
			ResultSchema: map[string]any{"type": "object", "required": []string{"name", "version"}},
			HTTP:         &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/workflows/{name}/versions/{version}"},
			Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
				return map[string]any{"name": p.Params["name"], "version": p.Params["version"]}, nil
			},
		},
		{
			Path: "test.workflow.action", Summary: "Workflow action", CLIHidden: true,
			Args:         []registry.Arg{{Name: "key", Required: true, Help: "Task key"}, {Name: "revision", Type: registry.Int, Required: true, Help: "Expected revision"}},
			ResultSchema: map[string]any{"type": "object", "required": []string{"key", "action"}},
			HTTP:         &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/tasks/{key}/workflow-override"},
			Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
				return map[string]any{"key": p.Params["key"], "action": p.Params["action"]}, nil
			},
		},
	} {
		if err := reg.Register(route); err != nil {
			t.Fatal(err)
		}
	}
	server := NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)

	resp, err := httpServer.Client().Get(httpServer.URL + "/api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var document struct {
		Result struct {
			Paths map[string]map[string]any `json:"paths"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&document); err != nil {
		t.Fatal(err)
	}
	if document.Result.Paths["/api/workflows/{name}/versions/{version}"]["get"] == nil ||
		document.Result.Paths["/api/tasks/{key}/workflow-override"]["post"] == nil {
		t.Fatalf("workflow route templates missing from OpenAPI: %#v", document.Result.Paths)
	}
	action := document.Result.Paths["/api/tasks/{key}/workflow-override"]["post"].(map[string]any)
	if action["requestBody"] == nil || action["responses"] == nil || action["parameters"] == nil {
		t.Fatalf("typed workflow action operation = %#v", action)
	}
	getOperation := document.Result.Paths["/api/workflows/{name}/versions/{version}"]["get"].(map[string]any)
	parameters := getOperation["parameters"].([]any)
	byName := map[string]map[string]any{}
	for _, raw := range parameters {
		p := raw.(map[string]any)
		byName[p["name"].(string)] = p
	}
	if byName["name"]["in"] != "path" || byName["name"]["schema"].(map[string]any)["type"] != "string" ||
		byName["version"]["schema"].(map[string]any)["type"] != "integer" || byName["verbose"]["in"] != "query" {
		t.Fatalf("GET parameter inference = %#v", byName)
	}
	bodySchema := action["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	properties := bodySchema["properties"].(map[string]any)
	if properties["key"] != nil || properties["revision"].(map[string]any)["type"] != "integer" {
		t.Fatalf("POST body schema includes path or misses revision: %#v", bodySchema)
	}

	resp, err = httpServer.Client().Get(httpServer.URL + "/api/workflows/dev/versions/7")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var envelope struct {
		Result map[string]any `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Result["name"] != "dev" || envelope.Result["version"] != float64(7) {
		t.Fatalf("bound workflow path params = %#v", envelope.Result)
	}
}

func TestRegistryHTTPHandlerReceivesRequestCancellation(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	if err := reg.Register(dispatch.Command{
		Path: "test.request.context", Summary: "request context", CLIHidden: true,
		HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/test/request-context"},
		Handler: func(_ *dispatch.Ctx, p registry.Request) (any, error) {
			ctx := p.Ctx
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpServer.URL+"/api/test/request-context", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		resp, _ := httpServer.Client().Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		close(done)
	}()
	<-started
	cancel()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not observe request cancellation")
	}
	<-done
}
