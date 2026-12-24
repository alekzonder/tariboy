package transport

import (
	"encoding/json"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContracts(t *testing.T) {
	app, err := api.New(nil, api.Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(&core.Runtime{}, app.Registry, nil, Access{Kind: Local}, nil, app.Commands...)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	offline, err := CoreDocument()
	if err != nil {
		t.Fatal(err)
	}
	expected, _ := json.Marshal(offline)
	for _, path := range []string{"/api/core/openrpc.json", "/openrpc.json"} {
		w := httptest.NewRecorder()
		q := httptest.NewRequest("GET", "http://localhost"+path, nil)
		q.RemoteAddr = "127.0.0.1:1234"
		s.ServeHTTP(w, q)
		var doc struct {
			Methods []struct {
				Name   string
				Params []any
			}
		}
		if strings.TrimSpace(w.Body.String()) != string(expected) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || len(doc.Methods) != len(app.Registry.Methods())+2 {
			t.Fatalf("%s: %d %d methods", path, w.Code, len(doc.Methods))
		}
	}
}

func TestDiscoverCommandSchema(t *testing.T) {
	doc, err := CoreDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Components.Schemas["daemon.discover.OperatorCommand"]; !ok {
		t.Fatal("operator command shadows its nested commandkit descriptor")
	}
	for _, m := range doc.Methods {
		if m.Name == "core.agent.list" && m.Watch == nil {
			t.Fatal("missing watch")
		}
		if m.Name == "daemon.shutdown" {
			t.Fatal("private command")
		}
	}
}
