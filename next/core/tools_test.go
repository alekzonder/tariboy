package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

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
