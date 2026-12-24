package moduleconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestConfigPrivateFiles(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	data := filepath.Join(base, "modules/sample/data")
	path := filepath.Join(data, filename)
	check(os.MkdirAll(data, 0700))
	check(os.Chmod(data, 0755))
	if f, err := Open(base, "sample", []byte(schema)); err == nil {
		f.Close()
		t.Error("accepted public data dir")
	}
	check(os.Chmod(data, 0700))
	f, err := Open(base, "sample", []byte(schema))
	check(err)
	defer f.Close()
	before := []byte("password: original\n")
	check(os.WriteFile(path, before, 0600))
	for _, kind := range []string{"public", "linked"} {
		unsafe := func(file string) {
			if kind == "public" {
				check(os.Chmod(file, 0644))
			} else {
				check(os.Link(file, path+".link"))
			}
		}
		unsafe(path)
		if _, err := f.Get(); err == nil {
			t.Error("accepted", kind, "config")
		}
		if kind == "public" {
			check(os.Chmod(path, 0600))
		} else {
			check(os.Remove(path + ".link"))
		}
		err := f.Edit(func(tmp string) error {
			check(os.Remove(tmp))
			check(os.WriteFile(tmp, []byte("password: replacement\n"), 0600))
			unsafe(tmp)
			return nil
		})
		current, readErr := os.ReadFile(path)
		check(readErr)
		if err == nil || !bytes.Equal(current, before) {
			t.Error("accepted", kind, "draft or replaced config")
		}
		if kind == "linked" {
			check(os.Remove(path + ".link"))
		}
	}
}

func TestConfigSerializesWrites(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	data := filepath.Join(base, "modules/sample/data")
	check(os.MkdirAll(data, 0700))
	f, err := Open(base, "sample", []byte(schema))
	check(err)
	defer f.Close()
	path := filepath.Join(data, filename)
	check(os.WriteFile(path, []byte("password: old\n"), 0600))
	// Simulate another writer holding the lock during replacement.
	dir, err := os.Open(data)
	check(err)
	defer dir.Close()
	check(syscall.Flock(int(dir.Fd()), syscall.LOCK_EX))
	done := make(chan error, 1)
	go func() { done <- f.Set("enabled", "false") }()
	select {
	case <-done:
		t.Fatal("set ignored the active writer")
	case <-time.After(100 * time.Millisecond):
	}
	check(os.WriteFile(path, []byte("password: new\n"), 0600))
	check(syscall.Flock(int(dir.Fd()), syscall.LOCK_UN))
	check(<-done)
	values, err := f.values()
	check(err)
	if values["password"] != "new" || values["enabled"] != false {
		t.Fatal("overwrote a concurrent secret")
	}
	err = f.Edit(func(tmp string) error {
		check(f.Set("enabled", "true"))
		return os.WriteFile(tmp, []byte("password: stale\n"), 0600)
	})
	if err == nil {
		t.Fatal("stale edit succeeded")
	}
}
