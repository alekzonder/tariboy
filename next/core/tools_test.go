package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestScopedMailbox(t *testing.T) {
	ctx := context.Background()
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cfg := mailAgent(t, r, nil)
	if a, err := r.Agents.Get(ctx, "bob"); err != nil || len(a.Capabilities) != 1 {
		t.Fatal(a, err)
	}
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	dir := r.spec("bob", "example").IterationDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	token, err := r.newTools("bob", "example", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.closeTools()
	c := &rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(r.toolPath("example")), Header: http.Header{}}
	client := mailkit.Client{RPC: c}
	if _, err := client.List(ctx, mailkit.ListParams{}); err == nil {
		t.Fatal("missing token")
	}
	c.Header.Set("Authorization", "Bearer "+token)
	denied := func() {
		t.Helper()
		for method, p := range map[string]any{
			"list":    mailkit.ListParams{},
			"current": mailkit.CurrentParams{}, "ack": mailkit.ReadParams{ID: 1},
			"read":  mailkit.ReadParams{ID: 1},
			"reply": mailkit.ReplyParams{ID: 1, Text: "reply"},
			"send":  mailkit.SendParams{To: []string{Operator}, Text: "test"},
		} {
			err := c.Call(ctx, "core.mail."+method, p, nil)
			if rpc, ok := errors.AsType[*rpckit.Error](err); !ok || rpc.Code != -32003 {
				t.Errorf("%s: %v", method, err)
			}
		}
	}
	denied()
	cfg.Capabilities = []string{"mail"}
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(ctx, mailkit.ListParams{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "core.mail.list", map[string]string{"as": "operator:local"}, nil); err == nil {
		t.Fatal("spoofing")
	}
	r.release("bob", "example")
	if err := r.restoreTools("bob", "example"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(ctx, mailkit.ListParams{}); err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities = nil
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	denied()
	r.release("bob", "example")
	if _, err := client.List(ctx, mailkit.ListParams{}); err == nil {
		t.Fatal("expired token")
	}
	if err := os.Truncate(filepath.Join(dir, "tools.token"), 0); err != nil {
		t.Fatal(err)
	}
	if err := r.restoreTools("bob", "example"); err == nil {
		t.Fatal("restored empty token")
	}
	if _, err := os.Lstat(r.toolPath("example")); !os.IsNotExist(err) {
		t.Fatal("socket after failed restore", err)
	}
}

func TestUnknownRecipientRPC(t *testing.T) {
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var reg rpckit.Registry
	if err := r.Mail.register(&reg, Operator); err != nil {
		t.Fatal(err)
	}
	err = reg.Call(t.Context(), "core.mail.send", mailkit.SendParams{To: []string{"agent:missing"}, Text: "hello"}, nil)
	var rpc *rpckit.Error
	if !errors.As(err, &rpc) || rpc.Code != -32004 {
		t.Fatal(err)
	}
}

type toolProviders []*module.Session

func (h toolProviders) Active() []*module.Session { return h }
func (h toolProviders) Ready(name string) *module.Session {
	for _, s := range h {
		if s.Manifest.Name == name {
			return s
		}
	}
	return nil
}

func TestToolEndpoint(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	started, stopped := make(chan struct{}), make(chan struct{})
	if err := rpckit.Register(&reg, "text.run", func(ctx context.Context, in struct {
		Text string `json:"text"`
	}) (string, error) {
		if in.Text == "wait" {
			close(started)
			<-ctx.Done()
			close(stopped)
			return "", ctx.Err()
		}
		return in.Text, nil
	}); err != nil {
		t.Fatal(err)
	}
	peer := toolProvider(t, ctx, &reg)
	providers := toolProviders{
		{Context: ctx, Peer: peer, Manifest: moduleproto.Manifest{Name: "zulu", Tools: []moduleproto.Binding{{Name: "run", Method: "text.run"}, {Name: "hidden", Method: "text.run"}}}},
		{Context: ctx, Peer: peer, Manifest: moduleproto.Manifest{Name: "alpha", Tools: []moduleproto.Binding{{Name: "show", Method: "text.run"}, {Name: "edit", Method: "text.run"}}}},
	}
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Services = &Services{host: providers, grants: func(_ context.Context, name string) ([]string, error) {
		if name != "bob" {
			return nil, nil
		}
		return []string{"zulu.run", "alpha.show", "alpha.edit"}, nil
	}}
	if err := r.serveTools("bob", "run", "secret"); err != nil {
		t.Fatal(err)
	}
	if timeout := r.tools["run"].WriteTimeout; timeout <= 0 || timeout > 30*time.Second {
		t.Fatal("unbounded tool response", timeout)
	}
	c := rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(r.toolPath("run")), Header: http.Header{"Authorization": {"Bearer secret"}}}
	defer c.Client.CloseIdleConnections()
	var tools []string
	if err := c.Call(ctx, "core.tool.list", struct{}{}, &tools); err != nil || !slices.Equal(tools, []string{"alpha.edit", "alpha.show", "zulu.run"}) {
		t.Fatal(tools, err)
	}
	call := func(name, text string) (string, error) {
		var out string
		err := c.Call(ctx, "core.tool.call", map[string]any{"name": name, "params": map[string]string{"text": text}}, &out)
		return out, err
	}
	if got, err := call("zulu.run", "hello"); err != nil || got != "hello" {
		t.Fatal(got, err)
	}
	if _, err := call("zulu.hidden", "private"); err == nil {
		t.Fatal("invoked ungranted tool")
	}
	done := make(chan error, 1)
	go func() { _, err := call("zulu.run", "wait"); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("tool did not block", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.release("bob", "run")
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("provider call survived iteration")
	}
	if err := <-done; err == nil {
		t.Fatal("delivered result after release")
	}
}
