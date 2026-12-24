package local_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func TestConfigOfflineRepair(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, src := t.TempDir(), t.TempDir()
	// Keep the derived Unix socket path below the CLI's limit.
	run, err := os.MkdirTemp("/tmp", "local-")
	check(err)
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", run)
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: base, RuntimeDir: run, ShimBin: "true", MailBin: "true"})
	check(err)
	check(r.Start(ctx))
	const manifest = `{"name":"sample","protocol":1,"version":"1","binary":"server","assets":{"config":"assets/config"}}`
	const schema = `{"type":"object","properties":{"port":{"type":"integer","minimum":1,"default":8080},"password":{"type":"string","secret":true,"default":""}}}`
	check(os.MkdirAll(filepath.Join(src, "assets/config"), 0700))
	check(os.WriteFile(filepath.Join(src, "module.json"), []byte(manifest), 0600))
	check(os.WriteFile(filepath.Join(src, "server"), []byte("#!/bin/sh\nexit 1\n"), 0700))
	check(os.WriteFile(filepath.Join(src, "assets/config/schema.json"), []byte(schema), 0600))
	_, err = r.Modules.Install(ctx, src, moduleproto.Permissions{})
	check(err)
	check(r.Close())

	command := func(args string, success bool) string {
		t.Helper()
		var out bytes.Buffer
		err := cli.Run(ctx, strings.Fields("--json module config "+args), strings.NewReader(""), &out, &out)
		if (err == nil) != success || strings.Contains(out.String(), "private") || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatalf("config %s: %s %v", args, &out, err)
		}
		if success && !json.Valid(out.Bytes()) {
			t.Fatal(out.String())
		}
		if err != nil {
			return err.Error()
		}
		return out.String()
	}
	if !strings.Contains(command("get sample", true), "8080") {
		t.Fatal("missing defaults")
	}
	for _, args := range []string{"get ../sample", "get missing", "set sample password private", "set sample unknown 4"} {
		command(args, false)
	}
	if !strings.Contains(command("set sample port 42", true), "restart") {
		t.Fatal("missing restart hint")
	}
	dir := filepath.Join(base, "modules/sample")
	data := filepath.Join(dir, "data")
	path := filepath.Join(data, "config.yaml")
	editor := filepath.Join(src, "editor")
	t.Setenv("EDITOR", editor)
	t.Setenv("VISUAL", "")
	edit := func(script string, success bool) {
		t.Helper()
		check(os.WriteFile(editor, []byte("#!/bin/sh\nset -e\n"+script+"\n"), 0700))
		command("edit sample", success)
	}
	check(os.WriteFile(path, []byte("port: [\npassword: private\n"), 0600))
	command("validate sample", false)
	edit(`echo 'port: 0' > "$1"`, false)
	command("validate sample", false)
	edit(`printf 'port: 9000\npassword: private\n' > "$1"`, true)
	command("validate sample", true)
	if !strings.Contains(command("get sample", true), "9000") {
		t.Fatal("repair failed")
	}
	edit(`if grep -q private "$1"; then exit 1; fi
echo 'port: 9001' > "$1"`, true)
	command("set sample port 9002", true)
	contents, err := os.ReadFile(path)
	check(err)
	if !bytes.Contains(contents, []byte("private")) || !bytes.Contains(contents, []byte("9002")) {
		t.Fatal("secret lost")
	}

	t.Run("storage format", func(t *testing.T) {
		marker := filepath.Join(base, "VERSION")
		version, err := os.ReadFile(marker)
		check(err)
		check(os.Remove(marker))
		for _, bad := range []string{"", "1\n"} {
			if bad != "" {
				check(os.WriteFile(marker, []byte(bad), 0600))
			}
			err := cli.Run(ctx, strings.Fields("module config set sample port 1"), nil, &bytes.Buffer{}, &bytes.Buffer{})
			current, readErr := os.ReadFile(path)
			check(readErr)
			if err == nil || !bytes.Equal(contents, current) {
				t.Error("accepted incompatible base or changed configuration")
			}
			if _, err := os.Lstat(marker); bad == "" && !os.IsNotExist(err) {
				t.Error("initialized missing marker")
			}
		}
		check(os.WriteFile(marker, version, 0600))
	})
	t.Run("public diagnostics", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(src, "private-editor"))
		check(os.WriteFile(path, []byte("password: 42\n"), 0600))
		for _, prefix := range []string{"", "--json "} {
			for _, op := range []string{"validate", "edit"} {
				var out bytes.Buffer
				err := cli.Run(ctx, strings.Fields(prefix+"module config "+op+" sample"), nil, &out, &out)
				if err == nil || strings.Contains(err.Error()+out.String(), src) {
					t.Errorf("%s%s exposed editor path or succeeded: %v", prefix, op, err)
					continue
				}
				if op == "validate" {
					want := "Field: config.password"
					if prefix != "" {
						want = `"field":"config.password"`
					}
					if !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "expected string") {
						t.Errorf("validation: %v", err)
					}
				}
			}
		}
		check(os.WriteFile(path, contents, 0600))
	})
	check(os.Rename(data, data+".old"))
	check(os.Symlink("data.old", data))
	command("get sample", false)
	check(os.Remove(data))
	check(os.Rename(data+".old", data))
	check(os.WriteFile(filepath.Join(dir, "package/assets/config/schema.json"), []byte(strings.Replace(schema, "true", "false", 1)), 0600))
	command("get sample", false)
}
