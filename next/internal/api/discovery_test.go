package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestDiscoveryCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("version", "2.5.1")
	write("opencode", `#!/bin/sh
case "$1" in
--version) cat "$HOME/version";;
models)
echo probe >> "$HOME/count"
if test -n "$OPENCODE_CONFIG"; then cat "$OPENCODE_CONFIG"; exit; fi
if test -f "$HOME/empty"; then exit 1; fi
echo provider/test
if test -f "$HOME/fail"; then echo secret >&2; exit 1; fi
echo provider/other;;
acp)
read line
echo '{"id":1,"result":{"protocolVersion":1,"agentInfo":{"version":"'$(cat "$HOME/version")'"}}}'
cat >/dev/null;;
esac
`)
	var d discoveryCache
	p := inspectRequest{Name: "opencode", CWD: home, Model: "provider/alias"}
	probe := func(count int, stale, limited bool) {
		t.Helper()
		got, err := d.inspect(t.Context(), p)
		b, _ := os.ReadFile(filepath.Join(home, "count"))
		if err != nil || got.Model != p.Model || got.Stale != stale || (got.Notice != "") != limited || strings.Contains(got.Notice, "secret") || strings.Count(string(b), "probe") != count {
			t.Fatalf("count=%s got=%+v err=%v", b, got, err)
		}
		want := 2
		if limited && !stale {
			want = 1
			if p.Model == "provider/empty" {
				want = 0
			}
		}
		if len(got.Fields["model"].Values) != want {
			t.Fatal(got)
		}
	}
	probe(1, false, false)
	probe(1, false, false)
	p.Refresh = true
	probe(2, false, false)
	write("fail", "")
	probe(3, true, true)
	p.Refresh = false
	probe(4, true, true)
	os.Remove(filepath.Join(home, "fail"))
	probe(5, false, false)
	write("fail", "")
	for k, v := range d.entries {
		v.at = v.at.Add(-5 * time.Minute)
		d.entries[k] = v
	}
	probe(6, true, true)
	p.Model = "provider/new"
	probe(7, false, true)
	os.Remove(filepath.Join(home, "fail"))
	probe(8, false, false)
	p.Mode = "exec"
	probe(9, false, false)
	p.CWD = t.TempDir()
	probe(10, false, false)
	t.Setenv("OPENCODE_CONFIG_CONTENT", "other provider")
	probe(11, false, false)
	write("version", "2.5.2")
	probe(12, false, false)
	probe(12, false, false)
	write("opencode.json", "{}")
	p.CWD = home
	probe(13, false, false)
	write("opencode.json", "{\"provider\":{}}")
	probe(14, false, false)
	write("empty", "")
	p.Model = "provider/empty"
	probe(15, false, true)
	os.Remove(filepath.Join(home, "empty"))
	probe(16, false, false)
	t.Run("relative project override", func(t *testing.T) {
		t.Setenv("OPENCODE_CONFIG", "custom.conf")
		for _, model := range []string{"provider/first", "provider/second"} {
			write("custom.conf", model)
			got, err := d.inspect(t.Context(), p)
			if values := got.Fields["model"].Values; err != nil || len(values) != 1 || values[0] != model {
				t.Fatalf("want %s, got %v (%v)", model, values, err)
			}
		}
	})
	d.managed = true
	p.Model = "alias"
	got, err := d.inspect(t.Context(), p)
	if err != nil || got.Notice == "" || got.Stale || len(got.Fields["model"].Values) != 0 {
		t.Fatal(got, err)
	}
}

func TestDiscoveryCacheBound(t *testing.T) {
	var d discoveryCache
	for i := range 65 {
		d.store([32]byte{byte(i)}, suggestions{at: time.Unix(int64(i), 0)})
	}
	if _, old := d.entries[[32]byte{}]; old || len(d.entries) != 64 {
		t.Fatal("oldest entry not evicted")
	}
	if cacheable(harnesskit.Field{Values: []string{"https://example.test/secret"}}) {
		t.Fatal("cached URL")
	}
}

func TestTerminalCommands(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"core.iteration.send-keys", "core.iteration.screen"} {
		ctx := rpckit.WithAuthorization(t.Context(), func() bool { return false })
		if err := a.Registry.Call(ctx, method, map[string]any{"id": "id"}, nil); err == nil || !strings.Contains(err.Error(), "access denied") {
			t.Fatal(method)
		}
	}
	for _, items := range []any{
		[]any{},
		[]any{map[string]string{"text": "private", "key": "Enter"}},
		[]any{map[string]string{"text": "", "key": "Enter"}},
		[]any{map[string]string{"text": strings.Repeat("x", 65537)}},
	} {
		err := a.Registry.Call(t.Context(), "core.iteration.send-keys", map[string]any{"id": "id", "items": items}, nil)
		if err == nil || !strings.Contains(err.Error(), "items") || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	}
}

func TestDiscoveryUsesLaunchPath(t *testing.T) {
	bin, cwd := t.TempDir(), t.TempDir()
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	script := `#!/bin/sh
case "$1" in
--version) version-helper;;
acp) read line; echo '{"id":1,"result":{"protocolVersion":1,"agentInfo":{"version":"2.5.1"}}}'; cat >/dev/null;;
models) echo probe >> count; echo provider/test;;
esac`
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true",
		Environment: append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var list []harnesskit.Capabilities
	if err := a.Registry.Call(t.Context(), "core.harness.list", nil, &list); err != nil {
		t.Fatal(err)
	}
	for _, caps := range list {
		if caps.Harness == "opencode" && !caps.Installed {
			t.Error("opencode missing in list")
		}
	}
	for i, version := range []string{"2.5.1", "2.5.1", "2.5.2"} {
		if err := os.WriteFile(filepath.Join(bin, "version-helper"), []byte("#!/bin/sh\necho "+version), 0700); err != nil {
			t.Fatal(err)
		}
		var got inspection
		err := a.Registry.Call(t.Context(), "core.harness.inspect", map[string]string{"name": "opencode", "cwd": cwd}, &got)
		count, _ := os.ReadFile(filepath.Join(cwd, "count"))
		if err != nil || !got.Installed || len(got.Fields["model"].Values) != 1 || strings.Count(string(count), "probe") != 1+i/2 {
			t.Fatalf("step %d: probes %q, got %+v err %v", i, count, got, err)
		}
	}
}
