package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestProviderCallerContext(t *testing.T) {
	ctx := t.Context()
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var reg rpckit.Registry
	if err := rpckit.Register(&reg, "text.run", func(_ context.Context, in moduleproto.Invocation) (moduleproto.Invocation, error) {
		return in, nil
	}); err != nil {
		t.Fatal(err)
	}
	provider := &module.Session{Context: ctx, Peer: toolProvider(t, ctx, &reg), Manifest: moduleproto.Manifest{
		Name: "sample", CallerContext: true,
		Services: []moduleproto.Service{{Name: "text", Methods: []string{"run"}}},
		Tools:    []moduleproto.Binding{{Name: "run", Method: "text.run"}},
	}}
	const method = "sample.text.run"
	caller := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "relay", Permissions: moduleproto.Permissions{Methods: []string{method, "core.agent.snapshot"}}}}
	r.Services.host = toolProviders{provider, caller}
	forged := json.RawMessage(`{"caller":{"kind":"operator","name":"mallory"},"params":{}}`)
	data, err := r.Services.Call(ctx, method, forged)
	if err != nil {
		t.Fatal(err)
	}
	var got moduleproto.Invocation
	if err := json.Unmarshal(data.(json.RawMessage), &got); err != nil || got.Caller != (moduleproto.Caller{Kind: "operator", Name: "local"}) || string(got.Params) != string(forged) {
		t.Fatal(got, err)
	}
	fromModule := r.moduleRegistry(caller)
	if err := fromModule.Call(ctx, method, forged, &got); err != nil || got.Caller != (moduleproto.Caller{Kind: "module", Name: "relay"}) || string(got.Params) != string(forged) {
		t.Fatal(got, err)
	}
	if err := r.store.Update(ctx, func(tx *sql.Tx) error {
		a := Agent{Config: AgentConfig{Name: "bob", Capabilities: []string{"sample.run"}}}
		if err := agent.Insert(ctx, tx, a); err != nil {
			return err
		}
		return iteration.Insert(ctx, tx, Iteration{Agent: "bob", ID: "run", Status: "running"})
	}); err != nil {
		t.Fatal(err)
	}
	var snap moduleproto.AgentSnapshot
	if err := fromModule.Call(ctx, "core.agent.snapshot", agentName{"bob"}, &snap); err != nil || !snap.Active || snap.LatestID != "run" || snap.LatestStatus != "running" || snap.Instance == "" {
		t.Fatal(snap, err)
	}
	if err := r.serveTools("bob", "run", "secret"); err != nil {
		t.Fatal(err)
	}
	defer r.closeTools()
	client := rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(r.toolPath("run")), Header: http.Header{"Authorization": {"Bearer secret"}}}
	defer client.Client.CloseIdleConnections()
	if err := client.Call(ctx, method, forged, nil); err == nil {
		t.Fatal("direct service call through agent socket")
	}
	call := map[string]any{"name": "sample.run", "params": forged}
	want := moduleproto.Caller{Kind: "agent", Name: "bob", Instance: snap.Instance, Iteration: "run"}
	if err := client.Call(ctx, "core.tool.call", call, &got); err != nil || got.Caller != want || string(got.Params) != string(forged) {
		t.Fatal(got, err)
	}
	if err := r.store.Update(ctx, func(tx *sql.Tx) error {
		return agent.LimitGrants(ctx, tx, Agent{Config: AgentConfig{Name: "bob"}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := fromModule.Call(ctx, "core.agent.snapshot", agentName{"bob"}, &snap); err != nil || len(snap.Capabilities) != 0 {
		t.Fatal(snap, err)
	}
	if err := client.Call(ctx, "core.tool.call", call, &got); err == nil {
		t.Fatal("revoked grant invoked provider")
	}
	if err := r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := agent.EndGrants(ctx, tx, "bob"); err != nil {
			return err
		}
		return iteration.Update(ctx, tx, &Iteration{Agent: "bob", ID: "run", Status: "completed"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.Call(ctx, "core.tool.call", call, &got); err == nil {
		t.Fatal("stale iteration called provider")
	}
}

func TestAgentSnapshotAndConditionalMail(t *testing.T) {
	ctx := t.Context()
	opts := Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	open := func() *Runtime {
		r, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}
	r := open()
	cfg := mailAgent(t, r, nil)
	snapshot := func() (moduleproto.AgentSnapshot, error) {
		t.Helper()
		reg, err := r.moduleMethods(&module.Session{Manifest: moduleproto.Manifest{Name: "sample"}})
		if err != nil {
			t.Fatal(err)
		}
		var got moduleproto.AgentSnapshot
		err = reg.Call(ctx, "core.agent.snapshot", agentName{"bob"}, &got)
		return got, err
	}
	before, err := snapshot()
	if err != nil || before.Name != "bob" || !strings.HasPrefix(before.Instance, "agent_") || before.Running || before.Active || !slices.Equal(before.Capabilities, []string{"mail"}) {
		t.Fatal(before, err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = open()
	if now, err := snapshot(); err != nil || !now.Running || now.Instance != before.Instance {
		t.Fatal(now, err)
	}
	var reg rpckit.Registry
	if err := r.Mail.register(&reg, Operator); err != nil {
		t.Fatal(err)
	}
	p := mailkit.SendParams{To: []string{"agent:bob"}, Text: "notice", Notice: true, Key: "one", IfInstance: before.Instance}
	if err := reg.Call(ctx, "core.mail.send", p, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	unavailable := func(err error) {
		t.Helper()
		if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != moduleproto.MailboxUnavailable {
			t.Fatal(err)
		}
	}
	_, err = snapshot()
	unavailable(err)
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	now, err := snapshot()
	if err != nil || now.Instance == "" || now.Instance == before.Instance {
		t.Fatal(now, err)
	}
	unavailable(reg.Call(ctx, "core.mail.send", p, nil))
	if letters, err := r.Mail.List(ctx, "agent:bob", mailkit.ListParams{}); err != nil || len(letters) != 0 {
		t.Fatal(letters, err)
	}
	p.IfInstance = now.Instance
	p.To = append(p.To, Operator)
	if err := reg.Call(ctx, "core.mail.send", p, nil); err == nil {
		t.Fatal("conditional broadcast")
	}
}

func TestProviderRevokedDuringGrantCheck(t *testing.T) {
	ctx := t.Context()
	var reg rpckit.Registry
	if err := rpckit.Register(&reg, "text.run", func(context.Context, struct{}) (string, error) { return "private", nil }); err != nil {
		t.Fatal(err)
	}
	host := &testModules{session: &module.Session{Context: ctx, Peer: toolProvider(t, ctx, &reg), Manifest: moduleproto.Manifest{Name: "sample", Tools: []moduleproto.Binding{{Name: "run", Method: "text.run"}}}}}
	checks := 0
	s := Services{host: host, grants: func(context.Context, string) ([]string, error) {
		checks++
		if checks == 2 {
			host.session = nil
		}
		return []string{"sample.run"}, nil
	}}
	if out, err := s.Tool(ctx, "bob", "sample.run", nil); err == nil || out != nil {
		t.Fatal("released result after revocation", out, err)
	}
}
