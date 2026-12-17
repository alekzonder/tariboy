package apischema_test

import (
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/sdk/apischema"
)

type sampleInner struct {
	N int `json:"n"`
}

type sampleResult struct {
	Name  string       `json:"name"`
	Inner sampleInner  `json:"inner"`
	Opt   *sampleInner `json:"opt,omitempty"`
}

func TestResultSchemasMatchRegistry(t *testing.T) {
	t.Parallel()
	got := registry.WithResult[sampleResult](registry.Command[struct{}]{Path: "x.y"})
	result, schemas := apischema.ResultSchemas(reflect.TypeFor[sampleResult]())
	if !reflect.DeepEqual(got.ResultSchema, result) {
		t.Fatalf("result = %v, registry = %v", result, got.ResultSchema)
	}
	if !reflect.DeepEqual(got.Schemas, schemas) {
		t.Fatalf("schemas = %v, registry = %v", schemas, got.Schemas)
	}
	if result["$ref"] != "#/components/schemas/sampleResult" {
		t.Fatalf("ref = %v", result["$ref"])
	}
	if _, ok := schemas["sampleInner"]; !ok {
		t.Fatalf("component sampleInner missing: %v", schemas)
	}
}
