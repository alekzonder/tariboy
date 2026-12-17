package core

import (
	"context"
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/libs/mailkit"
	"github.com/alekzonder/tariboy/libs/rpckit"
)

func TestScopedMailbox(t *testing.T) {
	ctx := context.Background()
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.serveTools("bob", "example", "one"); err != nil {
		t.Fatal(err)
	}
	defer r.closeTools()
	c := &rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(r.toolPath("example")), Header: http.Header{}}
	client := mailkit.Client{RPC: c}
	if _, err := client.List(ctx, mailkit.ListParams{}); err == nil {
		t.Fatal("missing token")
	}
	c.Header.Set("Authorization", "Bearer one")
	if _, err := client.List(ctx, mailkit.ListParams{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "core.mail.list", map[string]string{"as": "operator:local"}, nil); err == nil {
		t.Fatal("spoofing")
	}
	r.release("bob", "example")
	if _, err := client.List(ctx, mailkit.ListParams{}); err == nil {
		t.Fatal("expired token")
	}
}
