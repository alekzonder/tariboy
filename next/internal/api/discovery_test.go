package api

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	script := `#!/bin/sh
case "$1" in
--version) exit 1;;
--help) echo --standalone;;
debug) echo debug >> "$HOME/probes"; echo "$OPENCODE_CONFIG_CONTENT";;
models)
echo probe >> "$HOME/count"
if test -n "$OPENCODE_CONFIG"; then cat "$OPENCODE_CONFIG"; exit; fi
if test -f "$HOME/empty"; then exit 1; fi
echo provider/test
if test -f "$HOME/fail"; then echo secret >&2; exit 1; fi
echo provider/other
case "$OPENCODE_CONFIG_CONTENT" in *openai/small*) echo openai/small;; esac;;
acp)
case "$OPENCODE_CONFIG_CONTENT" in *127.0.0.1:1/v1*) exit 1;; esac
read line
echo '{"id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"delete":{}}}}}'
read line
test -n "$XDG_DATA_HOME" && test "$XDG_DATA_HOME" != "$HOME/.local/share" || exit 1
test "$OPENCODE_DB" = :memory: || exit 1
echo '{"id":2,"result":{"sessionId":"probe","configOptions":[{"id":"model","currentValue":"provider/test"},{"id":"effort","currentValue":"default","options":[{"value":"low"},{"value":"high"}]}]}}'
cat >/dev/null;;
esac
`
	write("opencode", script)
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
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			if _, err := d.inspect(t.Context(), p); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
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
	write("opencode", script+"# updated binary\n")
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
	t.Setenv("OPENCODE_DB", filepath.Join(home, "account.db"))
	p.Mode = "session"
	p.Model = "alias"
	got, err := d.inspect(t.Context(), p)
	if err != nil || got.Notice == "" || got.Stale || len(got.Fields["model"].Values) != 0 {
		t.Fatal(got, err)
	}
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"model":"provider/test","small_model":"openai/small","provider":{"provider":{"npm":"@ai-sdk/openai","options":{"baseURL":"http://127.0.0.1:1/v1"}}}}`)
	for model, want := range map[string][]string{
		"provider/test": {"provider/test", "provider/other"},
		"":              {"provider/test", "provider/other", "openai/small"},
	} {
		p.Model = model
		got, err := d.inspect(t.Context(), p)
		if err != nil || got.Notice != "" || got.Model != p.Model || !slices.Equal(got.Fields["model"].Values, want) {
			t.Fatalf("managed inspection of %q: %+v, %v", p.Model, got, err)
		}
		if p.Model != "" && got.Fields["model"].Default == p.Model {
			t.Error("selected model reported as implicit default")
		}
		if !slices.Equal(got.Fields["effort"].Values, []string{"low", "high"}) {
			t.Errorf("missing per-model ACP choices: %v", got.Fields["effort"])
		}
		before, _ := os.ReadFile(filepath.Join(home, "probes"))
		cached, err := d.inspect(t.Context(), p)
		after, _ := os.ReadFile(filepath.Join(home, "probes"))
		if err != nil || cached.Notice != "" || string(before) != string(after) {
			t.Fatalf("cached inspection relaunched OpenCode: %q -> %q (%v)", before, after, err)
		}
	}
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"provider":{"provider":{"npm":"@ai-sdk/openai","options":{"baseURL":"http://127.0.0.1:1/v1"}}}}`)
	p.Model = ""
	first, err := d.inspect(t.Context(), p)
	before, _ := os.ReadFile(filepath.Join(home, "probes"))
	second, nextErr := d.inspect(t.Context(), p)
	after, _ := os.ReadFile(filepath.Join(home, "probes"))
	if err != nil || nextErr != nil || first.Notice == "" || first.Notice != second.Notice || len(second.Fields["model"].Values) != 2 || string(before) != string(after) {
		t.Errorf("missing required model choices not reused: %+v -> %+v (%v %v)", first, second, err, nextErr)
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
--version) exit 1;;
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
	for i := range 2 {
		var got inspection
		err := a.Registry.Call(t.Context(), "core.harness.inspect", map[string]string{"name": "opencode", "cwd": cwd}, &got)
		count, _ := os.ReadFile(filepath.Join(cwd, "count"))
		if err != nil || !got.Installed || len(got.Fields["model"].Values) != 1 || strings.Count(string(count), "probe") != 1 {
			t.Fatalf("step %d: probes %q, got %+v err %v", i, count, got, err)
		}
	}
}

func TestMissingOpenCodeDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	t.Setenv("OPENCODE_AUTH_CONTENT", `{"openai":{"type":"oauth"},"kimi-code-plan-global":{"type":"api"}}`)
	script := `#!/bin/sh
case "$1" in
debug) echo '{}';;
models) test "$OPENCODE_DB" != :memory: || { echo unknown/free; exit; }; printf 'kimi-code-plan-global/chat\nunknown/free\nopenai/large\n';;
*) exit 1;;
esac`
	if err := os.WriteFile(filepath.Join(home, "opencode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d := discoveryCache{managed: true}
	for _, model := range []string{"", "unknown/free"} {
		got, err := d.inspect(t.Context(), inspectRequest{Name: "opencode", Mode: "session", CWD: home, Model: model})
		if err != nil || !slices.Equal(got.Fields["model"].Values, []string{"kimi-code-plan-global/chat"}) || !got.RequiresProxyModel || got.Fields["model"].Default != "" || !strings.Contains(got.Notice, "Choose") {
			t.Fatal(got, err)
		}
	}
}
