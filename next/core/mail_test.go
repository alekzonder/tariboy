package core

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestMailProducer(t *testing.T) {
	ctx := t.Context()
	dir, err := os.MkdirTemp("/tmp", "mail-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	o := Options{BaseDir: t.TempDir(), RuntimeDir: dir, ShimBin: "true", MailBin: "true"}
	r, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mailAgent(t, r, []string{"mail"})
	requests, err := r.Mail.Send(ctx, Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "ready?"})
	if err != nil {
		t.Fatal(err)
	}
	tools := func(id string) mailkit.Client {
		t.Helper()
		if err := r.serveTools("bob", id, "token"); err != nil {
			t.Fatal(err)
		}
		return mailkit.Client{RPC: &rpckit.HTTPClient{
			URL:    "http://local/",
			Client: rpckit.UnixClient(r.toolPath(id)),
			Header: http.Header{"Authorization": {"Bearer token"}},
		}}
	}
	first := tools("first")
	if _, err := first.Read(ctx, requests[0].ID); err != nil {
		t.Fatal(err)
	}
	p := mailkit.SendParams{To: []string{Operator}, Text: "working", Notice: true, Key: "status"}
	if _, err := first.Send(ctx, p); err != nil {
		t.Fatal(err)
	}
	r.release("bob", "first")
	later := tools("later")
	if _, err := later.Send(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := later.RPC.Call(ctx, "core.mail.reply", map[string]any{"id": requests[0].ID, "iteration_id": "first", "text": "spoof"}, nil); err == nil {
		t.Fatal("caller supplied iteration")
	}
	reply, err := later.Reply(ctx, mailkit.ReplyParams{ID: requests[0].ID, Text: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := r.Mail.List(ctx, Operator, mailkit.ListParams{})
	if err != nil || len(got) != 2 || got[0].IterationID != "first" || got[1].ID != reply.ID || got[1].IterationID != "later" || got[1].InReplyTo != requests[0].ID {
		t.Fatal(got, err)
	}
}

func mailAgent(t *testing.T, r *Runtime, grants []string) AgentConfig {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"Tariboyfile.yaml": "schema_version: 2\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./role.md\n",
		"role.md":          "test",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Images.Build(dir, "test", nil); err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Name: "bob", Image: "test", Harness: "stub", Capabilities: grants}
	if _, err := r.Agents.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}
