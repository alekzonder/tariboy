package rpckit

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVersions(t *testing.T) {
	var r Registry
	check(t, Register(&r, "version", func(ctx context.Context, _ struct{}) (string, error) {
		return APIVersion(ctx), nil
	}))
	h, p := pair(t, &r, nil)
	for _, c := range []interface {
		Call(context.Context, string, any, any) error
	}{&r, h, p} {
		var got string
		check(t, c.Call(WithAPIVersion(t.Context(), "1.2.3"), "version", nil, &got))
		if got != "1.2.3" {
			t.Fatal(got)
		}
		check(t, c.Call(t.Context(), "version", nil, &got))
		if got != "" {
			t.Fatal(got)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`[
  {"jsonrpc":"2.0","id":1,"method":"version","x-tariboy-api":"1.0.0"},
  {"jsonrpc":"2.0","id":2,"method":"version","x-tariboy-api":"2.0.0"},
  {"jsonrpc":"2.0","id":3,"method":"version","x-tariboy-api":null},
  {"jsonrpc":"2.0","id":4,"method":"version","x-tariboy-api":"1.2"}
 ]`)))
	var out []response
	check(t, json.Unmarshal(w.Body.Bytes(), &out))
	if len(out) != 4 || string(out[0].Result) != `"1.0.0"` || string(out[1].Result) != `"2.0.0"` || out[2].Error == nil || out[2].Error.Code != -32600 || out[3].Error == nil || out[3].Error.Code != -32600 {
		t.Fatal(w.Body)
	}
	if !CompatibleAPI("1.10.0", "1.9.9") || !CompatibleAPI("1.0.0", "1.0.2") || CompatibleAPI("1.0.0", "1.1.0") || CompatibleAPI("1.2.3", "2.0.0") || CompatibleAPI("1.02.0", "1.2.0") {
		t.Fatal("version mismatch")
	}
}

func TestIntegerFormats(t *testing.T) {
	type sample struct {
		Duration time.Duration
		Token    *uint64
		Number   int
	}
	b, err := Schema[sample]()
	check(t, err)
	if !strings.Contains(string(b), `"format":"int64"`) || !strings.Contains(string(b), `"format":"uint64"`) || strings.Count(string(b), `"format"`) != 2 {
		t.Fatal(string(b))
	}
}
