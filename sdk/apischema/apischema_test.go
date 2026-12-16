package apischema_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/sdk/apischema"
)

func TestResultSchemasPanicsOnInvalidType(t *testing.T) {
	t.Parallel()
	defer func() {
		r, _ := recover().(string)
		if !strings.Contains(r, "not a named struct") {
			t.Fatalf("panic = %q", r)
		}
	}()
	apischema.ResultSchemas(reflect.TypeFor[int]())
}

func TestNullableObject(t *testing.T) {
	t.Parallel()
	type wire struct {
		Avg   float64 `json:"avg"`
		Count int64   `json:"count"`
	}
	got, err := json.Marshal(apischema.NullableObject[wire]())
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(got, &schema); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"type": "object", "nullable": true, "additionalProperties": false,
		"required": []any{"avg", "count"},
		"properties": map[string]any{
			"avg":   map[string]any{"type": "number"},
			"count": map[string]any{"type": "integer"},
		},
	}
	if !reflect.DeepEqual(schema, want) {
		t.Fatalf("schema = %s, want %+v", got, want)
	}
}
