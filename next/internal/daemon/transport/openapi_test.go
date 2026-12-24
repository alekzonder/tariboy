package transport

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAPI(t *testing.T) {
	for _, kind := range []Listener{0, Public, Unix, Local, Legacy} {
		raw, err := OpenAPI(kind)
		check(t, err)
		var doc struct {
			OpenAPI string
			Paths   map[string]map[string]struct {
				Actions map[string]map[string]struct {
					Ref string `json:"$ref"`
				} `json:"x-tariboy-actions"`
			}
			Components struct{ Schemas map[string]json.RawMessage }
		}
		check(t, json.Unmarshal(raw, &doc))
		if doc.OpenAPI != "3.1.1" {
			t.Fatal(doc.OpenAPI)
		}
		secure := kind == 0 || kind == Public
		for path, want := range map[string]bool{"/login": secure, "/auth": secure, "/ws-ticket": secure || kind == Legacy, "/rpc": true, "/terminal": true, "/proof": false, "/openapi.json": true} {
			if (doc.Paths[path] != nil) != want {
				t.Fatalf("%v %s", kind, path)
			}
		}
		if !secure {
			continue
		}
		actions := doc.Paths["/auth"]["post"].Actions
		if len(actions) != 9 {
			t.Fatal(actions)
		}
		for _, act := range []string{"logout", "password.change", "cert.list", "cert.revoke", "session.list", "session.revoke", "token.list", "token.revoke", "token.create"} {
			for _, key := range []string{"params", "result"} {
				keyName, ok := strings.CutPrefix(actions[act][key].Ref, "#/components/schemas/")
				if !ok || doc.Components.Schemas[keyName] == nil {
					t.Fatalf("missing %s %s", act, key)
				}
			}
		}
	}
	if _, err := OpenAPI(Admin); err == nil {
		t.Fatal("admin API advertised")
	}
}
