package generate

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/api"
)

var update = flag.Bool("update-catalog", false, "write offline command metadata")

func TestCatalog(t *testing.T) {
	a, err := api.New(nil, api.Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]map[string]string{}
	for _, m := range a.Registry.Methods() {
		type schema struct {
			Properties map[string]struct{ Type string }
		}
		var s struct {
			schema
			Ref  string            `json:"$ref"`
			Defs map[string]schema `json:"$defs"`
		}
		if err := json.Unmarshal(m.Params, &s); err != nil {
			t.Fatal(err)
		}
		if s.Ref != "" {
			s.schema = s.Defs[strings.TrimPrefix(s.Ref, "#/$defs/")]
		}
		values := map[string]string{}
		for k, v := range s.Properties {
			values[k] = v.Type
		}
		fields[m.Name] = values
	}
	var commands []map[string]any
	for _, c := range a.Commands {
		commands = append(commands, map[string]any{"method": c.Method, "path": c.Path, "summary": c.Summary, "args": c.Args, "watch": len(c.Watch) > 0, "fields": fields[c.Method]})
	}
	b, err := json.MarshalIndent(commands, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		if err := os.WriteFile("../catalog.json", b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile("../catalog.json")
	if err != nil || !bytes.Equal(got, b) {
		t.Fatalf("run go generate ./internal/cli/remote (%v)", err)
	}
}
