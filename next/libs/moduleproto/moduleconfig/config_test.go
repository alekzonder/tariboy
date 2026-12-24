package moduleconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const schema = `{"type":"object","properties":{
 "server":{"type":"object","properties":{
 "name":{"type":"string","default":"local","pattern":"^[a-z]+$"},
 "port":{"type":"integer","minimum":1,"maximum":65535,"default":8080}}},
 "enabled":{"type":"boolean","default":true},
 "password":{"type":"string","secret":true,"default":""}}}`

type settings struct {
	Server struct {
		Name string
		Port int
	}
	Enabled  bool
	Password string
}

func TestConfigAtomic(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "modules/sample")
	data := filepath.Join(dir, "data")
	assets := filepath.Join(dir, "package/assets/config")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(os.MkdirAll(assets, 0700))
	check(os.Mkdir(data, 0700))
	check(os.WriteFile(filepath.Join(assets, "schema.json"), []byte(schema), 0600))
	t.Setenv("TARIBOY_MODULE_DATA_DIR", data)
	got, err := Load(settings{})
	check(err)
	if got.Server.Port != 8080 || !got.Enabled {
		t.Fatal(got)
	}
	f, err := Open(base, "sample", []byte(schema))
	check(err)
	defer f.Close()
	path := filepath.Join(data, "config.yaml")
	check(os.WriteFile(path, []byte("server:\n  name: custom\npassword: private\nenabled: false\n"), 0600))
	check(f.Set("server.port", "9000"))
	got, err = Load(settings{})
	check(err)
	if got.Server.Port != 9000 || got.Server.Name != "custom" || got.Password != "private" || got.Enabled {
		t.Fatal("partial set lost settings")
	}
	fi, err := os.Stat(path)
	check(err)
	if fi.Mode().Perm() != 0600 {
		t.Fatal(fi.Mode())
	}
	before, err := os.ReadFile(path)
	check(err)
	for key, value := range map[string]string{"server.port": "70000", "server.name": "!", "server.unset": "missing", "password": "private", "enabled": "no"} {
		if err := f.Set(key, value); err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "private") {
			t.Fatalf("%s: %v", key, err)
		}
		afterFailedSet, err := os.ReadFile(path)
		check(err)
		if !bytes.Equal(before, afterFailedSet) {
			t.Fatal("lost config")
		}
	}
	for _, bad := range []string{"server: {port: 0}", "server: {port: '9000'}", "server: {port: 1, port: 2}", "server: {unknown: true}", "enabled: true\n---\nenabled: false", "password: &x private\nserver: {name: *x}"} {
		check(os.WriteFile(path, []byte(bad), 0600))
		if _, err := Load(settings{}); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	check(os.WriteFile(path, before, 0600))
	check(os.Rename(path, path+".old"))
	check(os.Symlink("config.yaml.old", path))
	if _, err := Load(settings{}); err == nil {
		t.Fatal("followed config symlink")
	}
	if err := f.Set("enabled", "true"); err == nil {
		t.Fatal("replaced config symlink")
	}
}

func TestConfigEditorPreservesNestedSecret(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "modules/sample/data")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := Open(base, "sample", []byte(`{"type":"object","properties":{
 "enabled":{"type":"boolean","default":false},
 "account":{"type":"object","properties":{"password":{"type":"string","secret":true,"default":""}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	path := filepath.Join(data, filename)
	for _, enabled := range []string{"false", "wrong"} {
		if err := os.WriteFile(path, []byte("account: {password: private}\nenabled: "+enabled+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		err := f.Edit(func(tmp string) error {
			info, err := os.Stat(tmp)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("unprotected edit file")
			}
			return os.WriteFile(tmp, []byte("enabled: true\n"), 0600)
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(got, []byte("private")) {
			t.Errorf("secret lost while editing enabled=%s", enabled)
		}
	}
}

func TestConfigRejectsAmbiguousSchema(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(schema, `"secret":true`, `"secret":true,"secret":false`, 1),
		strings.Replace(schema, `"secret":true`, `"secret":true,"Secret":false`, 1),
		strings.Replace(schema, `"default":8080`, `"default":-1`, 1),
		strings.Replace(schema, `"pattern"`, `"patern"`, 1),
	} {
		if _, err := parseSchema([]byte(bad)); err == nil {
			t.Error("accepted invalid schema", bad)
		}
	}
}
