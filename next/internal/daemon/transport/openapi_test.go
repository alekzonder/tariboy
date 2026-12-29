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
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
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
		for path, want := range map[string]bool{"/login": secure, "/auth": secure, "/ws-ticket": secure || kind == Legacy, "/rpc": true, "/terminal": true, "/proof": false, "/openapi.json": true, "/thread-attachments": true, "/telemetry": true, "/thread-attachments/info": true} {
			if (doc.Paths[path] != nil) != want {
				t.Fatalf("%v %s", kind, path)
			}
		}
		for _, path := range []string{"/thread-attachments", "/thread-attachments/info"} {
			for _, status := range []string{"400", "404", "409", "413", "415", "429", "500", "507"} {
				reply := doc.Paths[path]["post"].Responses[status]
				if reply.Content["application/json"].Schema.Ref != "#/components/schemas/AttachmentError" || doc.Components.Schemas["AttachmentError"] == nil {
					t.Fatalf("missing error body for %s %s", path, status)
				}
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
