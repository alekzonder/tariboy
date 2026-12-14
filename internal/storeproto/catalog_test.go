package storeproto

import (
	"encoding/json"
	"reflect"
	"testing"
)

func checkCatalogWire[T any](t *testing.T, value T, wire string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil || string(got) != wire {
		t.Errorf("%T encoded as %s, %v, want %s", value, got, err, wire)
	}
	var decoded T
	if err := json.Unmarshal([]byte(wire), &decoded); err != nil || !reflect.DeepEqual(decoded, value) {
		t.Errorf("%s decoded as %+v, %v", wire, decoded, err)
	}
}

func TestCatalogWire(t *testing.T) {
	t.Parallel()
	if CatalogReadService != "catalog.read" || CatalogAddService != "catalog.add" {
		t.Fatalf("catalog services = %q, %q", CatalogReadService, CatalogAddService)
	}
	checkCatalogWire(t, CatalogReadRequest{}, `{"setup":false}`)
	checkCatalogWire(t, CatalogReadRequest{Setup: true}, `{"setup":true}`)
	checkCatalogWire(t, CatalogReadResult{Registrations: []RegistrationSource{}}, `{"registrations":[]}`)
	checkCatalogWire(t, CatalogReadResult{Registrations: []RegistrationSource{{Name: "dev", Source: "/src"}}},
		`{"registrations":[{"name":"dev","source":"/src"}]}`)
	checkCatalogWire(t, CatalogAddRequest{Name: "dev", Source: "/src"}, `{"name":"dev","source":"/src","ref":""}`)
	checkCatalogWire(t, CatalogAddRequest{Name: "repo", Source: "git:repo", Ref: "main"},
		`{"name":"repo","source":"git:repo","ref":"main"}`)
	checkCatalogWire(t, Registration{Name: "repo", Source: "git:repo", Path: "/stores/repo", Ref: "main", Commit: "abc"},
		`{"name":"repo","source":"git:repo","path":"/stores/repo","ref":"main","commit":"abc"}`)
}

func TestCatalogRejectsInvalidRequests(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`null`, `{}`, `{"setup":null}`, `{"Setup":true}`, `{"setup":1}`,
		`{"setup":false,"setup":true}`, `{"setup":true,"other":true}`, `{"setup":true}{}`,
	} {
		var req CatalogReadRequest
		if err := json.Unmarshal([]byte(body), &req); err == nil {
			t.Errorf("accepted read %s", body)
		}
	}
	for _, body := range []string{
		`null`, `{"name":`, `{"source":"/src","ref":""}`, `{"name":"a","ref":""}`, `{"name":"a","source":"/src"}`,
		`{"name":null,"source":"/src","ref":""}`, `{"name":"a","source":null,"ref":""}`, `{"name":"a","source":"/src","ref":null}`,
		`{"name":"a","source":"/src","ref":false}`, `{"name":"a","source":"/src","ref":"","name":"b"}`,
		`{"name":"a","source":"/src","ref":"","other":""}`, `{"name":"a","source":"/\ud800","ref":""}`,
	} {
		var req CatalogAddRequest
		if err := json.Unmarshal([]byte(body), &req); err == nil {
			t.Errorf("accepted add %s", body)
		}
	}
}
