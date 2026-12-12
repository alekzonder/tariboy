package tasksmodule_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

var updateServiceOpenAPI = flag.Bool("update-service-openapi", false, "rewrite testdata/services.openapi.json")

func TestServiceOpenAPISnapshot(t *testing.T) {
	t.Parallel()
	svc := &tasks.Service{}
	m := tasksmodule.New(tasksmodule.Config{Version: "1.0.0", Metrics: svc, Assessment: svc, Titles: svc})
	doc := serviceOpenAPI(t, m.FullManifest().API.ServiceRoutes)
	got, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const snapshot = "testdata/services.openapi.json"
	if *updateServiceOpenAPI {
		if err := os.WriteFile(snapshot, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const update = "go test ./internal/modules/tasks -run TestServiceOpenAPISnapshot -update-service-openapi"
	want, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("%v; create it with: %s", err, update)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("the Tasks service OpenAPI document differs from %s; update it with: %s", snapshot, update)
	}
}

func serviceOpenAPI(t *testing.T, routes []modproto.ServiceRoute) map[string]any {
	t.Helper()
	paths := map[string]any{}
	schemas := map[string]map[string]any{}
	for _, route := range routes {
		for name, schema := range route.Schemas {
			if old, ok := schemas[name]; ok && !reflect.DeepEqual(old, schema) {
				t.Fatalf("services declare different schemas named %s", name)
			}
			schemas[name] = schema
		}
		paths["/services/"+route.Name] = map[string]any{"post": map[string]any{
			"operationId": route.Name,
			"summary":     route.Summary,
			"requestBody": map[string]any{"required": true, "content": serviceJSON(route.RequestSchema)},
			"responses": map[string]any{
				"200":     serviceResponse("Success", "result", route.ResultSchema),
				"default": serviceResponse("Typed error", "error", serviceErrorSchema()),
			},
		}}
	}
	return map[string]any{
		"openapi":    "3.0.3",
		"info":       map[string]any{"title": "Tasks service API", "version": "v1"},
		"paths":      paths,
		"components": map[string]any{"schemas": schemas},
	}
}

func serviceJSON(schema map[string]any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

func serviceResponse(description, field string, schema map[string]any) map[string]any {
	return map[string]any{
		"description": description,
		"content": serviceJSON(map[string]any{
			"type":     "object",
			"required": []string{"ok", field},
			"properties": map[string]any{
				"ok": map[string]any{"type": "boolean"}, field: schema,
			},
		}),
	}
}

func serviceErrorSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"code", "message"},
		"properties": map[string]any{
			"code":    map[string]any{"type": "string"},
			"message": map[string]any{"type": "string"},
			"details": map[string]any{"type": "object"},
		},
	}
}
