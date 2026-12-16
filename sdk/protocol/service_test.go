package protocol_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestServiceRouteJSONRoundTrip(t *testing.T) {
	t.Parallel()
	src := modproto.ServiceRoute{
		Name:          "metrics.snapshot",
		Summary:       "Read a metrics snapshot",
		RequestSchema: map[string]any{"$ref": "#/components/schemas/MetricsRequest"},
		ResultSchema:  map[string]any{"$ref": "#/components/schemas/MetricsResult"},
		Schemas: map[string]map[string]any{
			"MetricsRequest": {"type": "object"},
			"MetricsResult":  {"type": "object"},
		},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"name":"metrics.snapshot","summary":"Read a metrics snapshot","request_schema":{"$ref":"#/components/schemas/MetricsRequest"},"result_schema":{"$ref":"#/components/schemas/MetricsResult"},"schemas":{"MetricsRequest":{"type":"object"},"MetricsResult":{"type":"object"}}}`
	if string(raw) != want {
		t.Fatalf("JSON = %s, want %s", raw, want)
	}
	var got modproto.ServiceRoute
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, src) {
		t.Fatalf("round trip = %#v, want %#v", got, src)
	}
}

func TestEmptyServiceRoutesAreOmitted(t *testing.T) {
	t.Parallel()
	for _, api := range []modproto.API{{}, {ServiceRoutes: []modproto.ServiceRoute{}}} {
		raw, err := json.Marshal(api)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "service_routes") {
			t.Fatalf("empty service routes are present in %s", raw)
		}
	}
}
