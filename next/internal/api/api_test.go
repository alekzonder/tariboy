package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestOffline(t *testing.T) {
	t.Parallel()
	want := Identity{PID: 123, Instance: "test", Version: "v1"}
	a, err := New(nil, want, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got Identity
	if err := a.Registry.Call(t.Context(), "daemon.status", nil, &got); err != nil || got != want {
		t.Fatal(got, err)
	}
	if err := a.Registry.Call(t.Context(), "daemon.usage", nil, nil); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
	for _, method := range []string{"daemon.usage", "core.transcript"} {
		rpc, ok := errors.AsType[*rpckit.Error](a.Registry.Call(t.Context(), method, nil, nil))
		if !ok || !strings.Contains(string(rpc.Data), "proxy.unavailable") {
			t.Errorf("no public diagnostic for %s", method)
		}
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
		if (len(cmd.Watch) > 0) != slices.Contains([]string{"thread list", "thread page", "thread pending", "thread get", "thread output", "agent activity", "iteration output", "agent list", "agent get", "iteration get", "iteration list", "mail list", "module list", "module inspect", "operation inspect"}, path) {
			t.Fatal(cmd)
		}
	}
	for _, path := range []string{
		"agent create", "agent update", "agent list", "agent assign", "agent get", "agent start", "agent stop", "agent remove",
		"iteration screen", "iteration send-keys", "iteration respond", "iteration start", "iteration status", "iteration resize", "iteration list", "iteration cancel", "iteration get", "iteration logs",
		"image build", "image push", "image pull", "image list", "image inspect", "mail send", "mail reply", "mail read", "mail list",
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
		if slices.ContainsFunc(c.Commands, func(d OperatorCommand) bool {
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
	write("Tariboyfile.yaml", "schema_version: 4\ncapabilities: [{name: mail}]\nprompts:\n  - file: ./hello.md\n")
	write("hello.md", "Hello")
	call("image.build", map[string]string{"source": dir, "name": "demo"}, nil)
	var built core.Image
	call("image.inspect", reference{"demo"}, &built)
	var images []core.Image
	call("image.list", nil, &images)
	if len(images) != 1 || images[0].Digest != built.Digest || built.Digest == "" {
		t.Fatal(images, built)
	}
	call("agent.create", core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}, nil)
	var assigned core.Agent
	call("agent.assign", assignment{"bob", "demo"}, &assigned)
	if assigned.Digest != built.Digest {
		t.Fatal(assigned)
	}
	checkAgentUpdate(t, call)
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
	it := checkClaim(t, r, client)
	checkLogs(t, a, base, it)
	var threads []core.Thread
	call("thread.list", core.ThreadFilter{Agent: "bob"}, &threads)
	if len(threads) != 1 || threads[0].ID != it.ThreadID || threads[0].IterationID != it.ID || threads[0].Agent != "bob" {
		t.Fatal(threads)
	}
	err = a.Registry.Call(ctx, "core.thread.send", core.ThreadSend{ID: it.ThreadID, Text: "late"}, nil)
	if rpc, ok := errors.AsType[*rpckit.Error](err); !ok || !strings.Contains(string(rpc.Data), "thread fork") {
		t.Fatal(err)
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

	var installed []core.ModuleInfo
	call("module.list", nil, &installed)
	var info core.ModuleInfo
	call("module.inspect", named{"sample"}, &info)
	if len(installed) != 1 || installed[0].Manifest.Name != "sample" || info.Manifest.Name != "sample" || info.Enabled {
		t.Fatal(installed, info)
	}
	checkPurge(t, r, a, client)
	checkPages(t, a, call)
}

func checkClaim(t *testing.T, r *core.Runtime, client mailkit.Client) core.Iteration {
	ctx := t.Context()
	// The empty PATH fails preparation after the transaction claims the letter.
	it, err := r.Iterations.Start(ctx, "bob")
	if err == nil || len(it.Letters) != 1 {
		t.Fatal(it, err)
	}
	sent, err := client.List(ctx, mailkit.ListParams{Sent: true})
	if err != nil || len(sent) != 1 || sent[0].Read {
		t.Fatal(sent, err)
	}
	return it
}

func checkLogs(t *testing.T, a *API, base string, it core.Iteration) {
	ctx := t.Context()
	dir := filepath.Join(base, "agents", it.Agent, "iterations", it.ID, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"a", "\x00"} {
		data := strings.Repeat(ch, 512<<10-4) + "tail"
		if err := os.WriteFile(filepath.Join(dir, "harness.stdout.log"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var got string
		err := a.Registry.Call(ctx, "core.iteration.logs", logs{it.ID, "stdout"}, &got)
		if err != nil || !strings.HasSuffix(got, "tail") || (ch == "a" && got != data) {
			t.Errorf("log tail length %d, err %v", len(got), err)
		}
		if err := a.Registry.Call(ctx, "core.iteration.logs", iterationID{it.ID}, &got); err != nil || !strings.Contains(got, "[stdout] ") || !strings.HasSuffix(got, "tail\n") {
			t.Fatal(len(got), err)
		}
	}
	var journal string
	if err := a.Registry.Call(ctx, "core.thread.logs", logs{it.ThreadID, "stdout"}, &journal); err != nil || !strings.HasSuffix(journal, "tail") {
		t.Fatal(len(journal), err)
	}
	var snapshot core.IterationOutput
	if err := a.Registry.Call(ctx, "core.thread.output", core.ThreadID{ID: it.ThreadID}, &snapshot); err != nil || snapshot.ID != it.ThreadID || !strings.HasSuffix(snapshot.Text, "tail\n") {
		t.Fatal(len(snapshot.Text), err)
	}
	if err := a.Registry.Call(ctx, "core.iteration.respond", decision{it.ID, "perm", "allow"}, nil); err == nil || !strings.Contains(err.Error(), "iteration already finished") {
		t.Fatal("late decision", err)
	}
	var output core.IterationOutput
	if err := a.Registry.Call(ctx, "core.iteration.output", iterationID{it.ID}, &output); err != nil || output.ID != it.ID || output.Status == "running" || !strings.HasSuffix(output.Text, "tail\n") {
		t.Fatalf("journal fallback: id=%q status=%q bytes=%d error=%v", output.ID, output.Status, len(output.Text), err)
	}
}

func checkPurge(t *testing.T, r *core.Runtime, a *API, client mailkit.Client) {
	ctx := t.Context()

	letters, err := client.Send(ctx, mailkit.SendParams{To: []string{"module:sample"}, Text: "question"})
	if err != nil || len(letters) != 1 || letters[0].Status != "pending" {
		t.Fatal(letters, err)
	}
	changes, stop := r.Events.Subscribe()
	defer stop()
	if err := a.Registry.Call(ctx, "core.module.uninstall", map[string]any{"name": "sample", "purge": true}, nil); err != nil {
		t.Fatal(err)
	}
	sent, err := client.List(ctx, mailkit.ListParams{Thread: letters[0].Thread})
	if err != nil || len(sent) != 1 || sent[0].Status != "closed" || !strings.HasPrefix(sent[0].To, "retired:") {
		t.Fatal(sent, err)
	}
	checkMailWatch(t, a, changes)
}

func checkMailWatch(t *testing.T, a *API, changes <-chan core.Event) {
	t.Helper()
	for len(changes) > 0 {
		e := <-changes
		for _, cmd := range a.Commands {
			if cmd.Method == "core.mail.list" && slices.ContainsFunc(cmd.Watch, func(prefix string) bool { return strings.HasPrefix(e.Name, prefix) }) {
				return
			}
		}
	}
	t.Error("mail watch missed change")
}

func checkPages(t *testing.T, a *API, call func(string, any, any)) {
	oversized := core.AgentConfig{Name: "giant", Image: "demo", Harness: "stub", PermissionMode: "default", Prompt: strings.Repeat("x", rpckit.MaxMessageSize-1024)}
	if err := a.Registry.Call(t.Context(), "core.agent.create", oversized, nil); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatal("oversized agent", err)
	}

	for _, name := range []string{"carol", "dana"} {
		call("agent.create", core.AgentConfig{Name: name, Image: "demo", Harness: "stub", PermissionMode: "default", Prompt: strings.Repeat("x", 550000)}, nil)
	}
	var page []core.Agent
	call("agent.list", nil, &page)
	if len(page) != 2 || page[1].Name != "carol" {
		t.Fatal(len(page))
	}
	call("agent.list", map[string]string{"after": page[1].Name}, &page)
	if len(page) != 1 || page[0].Name != "dana" {
		t.Fatal(len(page))
	}
	call("agent.list", map[string]string{"after": "dana"}, &page)
	if len(page) != 0 {
		t.Fatal("expected end of list")
	}

	call("iteration.list", map[string]string{"name": "bob", "after": "missing"}, nil)
}

func TestAgentUpdateFlags(t *testing.T) {
	t.Parallel()
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range a.Commands {
		if cmd.Method != "core.agent.update" {
			continue
		}
		for _, value := range []string{"1", "0"} {
			p, err := cmd.Definition.Parse([]string{"--interactive", value, "--name", "test"})
			if err != nil || len(p) != 2 || p["name"] != "test" || p["interactive"] != (value == "1") {
				t.Fatal(p, err)
			}
		}
		return
	}
	t.Fatal("missing agent update")
}

func checkAgentUpdate(t *testing.T, call func(string, any, any)) {
	t.Helper()
	call("agent.update", map[string]any{"name": "bob", "model": "small", "timeout_seconds": 10, "prompt": "hello", "interactive": true}, nil)
	var a core.Agent
	call("agent.get", map[string]string{"name": "bob"}, &a)
	if a.ExecutionMode != "tmux" || a.TimeoutSeconds != 10 || a.Prompt != "hello" {
		t.Fatal(a)
	}
	call("agent.update", map[string]any{"name": "bob", "timeout_seconds": 0, "prompt": "", "interactive": false}, nil)
	var b core.Agent
	call("agent.get", map[string]string{"name": "bob"}, &b)
	if b.ExecutionMode != "exec" || b.Interactive || b.TimeoutSeconds != 0 || b.Prompt != "" || b.Model != "small" || b.Image != "demo" || b.Harness != "stub" || b.Digest != a.Digest {
		t.Fatal(b)
	}
}

func TestProviderActivity(t *testing.T) {
	p := &providers{live: true}
	r := &core.Runtime{Modules: p}
	calls := 0
	ctx := WithActivity(t.Context(), func(touch bool) bool { calls++; return touch })
	if providerActivity(ctx, r, "sample.messages.missing") == nil || calls != 0 {
		t.Fatal("unknown method renewed session")
	}
	if err := providerActivity(ctx, r, "sample.messages.ping"); err != nil || calls != 1 {
		t.Fatal("valid method", err, calls)
	}
	p.live = false
	if providerActivity(ctx, r, "sample.messages.ping") == nil || calls != 1 {
		t.Fatal("stopped provider renewed session")
	}
}
