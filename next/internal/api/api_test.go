package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/core"
	"github.com/alekzonder/tariboy/libs/mailkit"
	"github.com/alekzonder/tariboy/libs/moduleproto"
	"github.com/alekzonder/tariboy/libs/rpckit"
)

func TestOffline(t *testing.T) {
	t.Parallel()
	want := Identity{123, "test", "v1"}
	a, err := New(nil, want, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got Identity
	if err := a.Registry.Call(t.Context(), "daemon.status", nil, &got); err != nil || got != want {
		t.Fatal(got, err)
	}
	if err := a.Registry.Call(t.Context(), "daemon.usage", nil, nil); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal(err)
	}
	methods := a.Registry.Methods()
	paths := map[string]bool{}
	for _, cmd := range a.Commands {
		path := strings.Join(cmd.Path, " ")
		if paths[path] || path == "" || cmd.Summary == "" {
			t.Fatal(cmd)
		}
		paths[path] = true
		i := slices.IndexFunc(methods, func(m rpckit.Method) bool { return m.Name == cmd.Method })
		if i < 0 {
			t.Fatal(cmd)
		}
		for _, arg := range cmd.Args {
			if !strings.Contains(string(methods[i].Params), `"`+arg+`"`) {
				t.Fatal(cmd)
			}
		}
		if (len(cmd.Watch) > 0) != slices.Contains([]string{"agent list", "agent get", "iteration get", "iteration list", "mail list", "module list", "module inspect"}, path) {
			t.Fatal(cmd)
		}
	}
	for _, path := range []string{
		"agent create", "agent update", "agent list", "agent assign", "agent get", "agent start", "agent stop", "agent remove",
		"iteration start", "iteration status", "iteration resize", "iteration list", "iteration cancel", "iteration get", "iteration logs",
		"image build", "image list", "image inspect", "mail send", "mail reply", "mail read", "mail list",
		"module preview", "module install", "module list", "module inspect", "module enable", "module disable", "module restart", "module logs", "module uninstall", "daemon usage",
	} {
		if !paths[path] {
			t.Errorf("missing %s", path)
		}
	}
}

type providers struct {
	core.Modules
	live bool
}

func (p *providers) List(context.Context) ([]core.ModuleInfo, error) {
	return []core.ModuleInfo{{Running: p.live, Enabled: true, Manifest: moduleproto.Manifest{
		Name:     "sample",
		Services: []moduleproto.Service{{Name: "messages", Methods: []string{"ping"}}},
		Commands: []moduleproto.Binding{{Name: "send", Method: "messages.ping"}},
	}}}, nil
}

func TestDiscovery(t *testing.T) {
	t.Parallel()
	p := &providers{}
	a, err := New(&core.Runtime{Modules: p}, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"daemon.shutdown", "private.test", "daemon.watch"} {
		if err := rpckit.Register(a.Registry, name, func(context.Context, struct{}) (bool, error) { return true, nil }); err != nil {
			t.Fatal(err)
		}
	}
	for _, live := range []bool{false, true, false} {
		p.live = live
		var c Catalog
		if err := a.Registry.Call(t.Context(), "daemon.discover", nil, &c); err != nil {
			t.Fatal(err)
		}
		has := func(name string) bool {
			return slices.ContainsFunc(c.Methods, func(m rpckit.Method) bool { return m.Name == name })
		}
		if has("daemon.shutdown") || has("private.test") || !has("daemon.watch") || has("sample.messages.ping") != live {
			t.Fatal("unexpected method visibility", live)
		}
		if slices.ContainsFunc(c.Commands, func(d Command) bool {
			return strings.Join(d.Path, " ") == "sample send" && d.Method == "sample.messages.ping"
		}) != live {
			t.Fatal("unexpected command visibility", live)
		}
	}
}

// Sequential because the runtime inherits isolated process paths.
func TestOperator(t *testing.T) {
	ctx := t.Context()
	base, run := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", run)
	r, err := core.Open(core.Options{BaseDir: base, RuntimeDir: run, ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, in, out any) {
		t.Helper()
		if err := a.Registry.Call(ctx, "core."+method, in, out); err != nil {
			t.Fatal(method, err)
		}
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("Tariboyfile.yaml", "schema_version: 2\nprompts:\n  - file: ./hello.md\n")
	write("hello.md", "Hello")
	call("image.build", map[string]string{"source": dir, "name": "demo"}, nil)
	call("agent.create", core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub"}, nil)
	var agents []core.Agent
	call("agent.list", nil, &agents)
	if len(agents) != 1 || agents[0].Name != "bob" {
		t.Fatal(agents)
	}
	if err := a.Registry.Call(ctx, "core.mail.send", map[string]any{"from": "agent:bob", "to": []string{core.Operator}, "text": "bad"}, nil); err == nil {
		t.Fatal("accepted forged sender")
	}
	client := mailkit.Client{RPC: a.Registry}
	letters, err := client.Send(ctx, mailkit.SendParams{To: []string{"agent:bob"}, Text: "hello"})
	if err != nil || len(letters) != 1 || letters[0].From != core.Operator {
		t.Fatal(letters, err)
	}
	dir = t.TempDir()
	write("module.json", `{"name":"sample","version":"1","protocol":1,"binary":"program","permissions":{"methods":["core.agent.list"]}}`)
	write("program", "#!/bin/sh\nexit 1\n")
	var m moduleproto.Manifest
	call("module.preview", map[string]string{"path": dir}, &m)
	if err := a.Registry.Call(ctx, "core.module.install", map[string]any{"path": dir, "approved": moduleproto.Permissions{}}, nil); err == nil {
		t.Fatal("accepted missing grant")
	}
	call("module.install", map[string]any{"path": dir, "approved": m.Permissions}, nil)
}
