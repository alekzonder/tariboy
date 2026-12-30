package moduleconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSettings(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "modules/sample/data")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	const spec = `{"type":"object","properties":{
 "server":{"type":"object","properties":{
 "name":{"type":"string","default":"local","label":"Name","hint":"Server name"},
 "password":{"type":"string","secret":true,"default":""},
 "port":{"type":"integer","minimum":1,"default":8080}}},
 "enabled":{"type":"boolean","default":true}}}`
	open := func(schema string) *File {
		t.Helper()
		f, err := Open(base, "sample", []byte(schema))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	f := open(spec)
	path := filepath.Join(data, filename)
	before := "server: {password: private, name: custom}\n"
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	fields, rev, err := f.Settings()
	want := []Setting{
		{Key: "enabled", Type: "boolean", Value: "true"},
		{Key: "server.name", Type: "string", Value: "custom", Label: "Name", Hint: "Server name"},
		{Key: "server.port", Type: "integer", Value: "8080"},
	}
	if err != nil || rev == "" || !slices.Equal(fields, want) {
		t.Fatalf("settings: %#v %v", fields, err)
	}
	for _, changes := range []map[string]string{nil, {"enabled": "false", "server.port": "0"}, {"server.password": "replacement"}, {"foo": "invalid"}} {
		if err := f.Configure(rev, changes); err == nil {
			t.Fatal("accepted invalid change")
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != before {
			t.Fatal("partial write")
		}
	}
	changes := map[string]string{"enabled": "false", "server.port": "9000"}
	other := filepath.Join(base, "modules/other/data")
	if err := os.MkdirAll(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, filename), []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	sibling, err := Open(base, "other", []byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	defer sibling.Close()
	if err := sibling.Configure(rev, changes); !errors.Is(err, ErrConflict) {
		t.Fatalf("revision from a different module: %v", err)
	}
	if err := open(spec+" ").Configure(rev, changes); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed schema: %v", err)
	}
	if err := f.Configure("", changes); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing revision: %v", err)
	}
	if err := open(spec).Configure(rev, changes); err != nil {
		t.Fatal(err)
	}
	if err := f.Configure(rev, changes); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	values, err := f.values()
	if err != nil {
		t.Fatal(err)
	}
	server := values["server"].(map[string]any)
	if server["password"] != "private" || server["name"] != "custom" || server["port"] != 9000 || values["enabled"] != false {
		t.Fatal("incorrect batch update")
	}
}
