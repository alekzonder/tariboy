package core

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	o.MailPolicy = mailkit.DefaultPolicy()
	o.MailPolicy.MaxQueueSize = 1
	o.MailPolicy.MaxMessageSize = 4096
	r, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mailAgent(t, r, []string{"mail"})
	if _, err := r.Events.Replay(ctx, "mail-test"); err != nil {
		t.Fatal(err)
	}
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
	_, err = first.Send(ctx, mailkit.SendParams{To: []string{"agent:bob"}, Text: strings.Repeat("x", 4097)})
	if rpcErr, ok := errors.AsType[*rpckit.Error](err); !ok || string(rpcErr.Data) != `{"max_message_size":4096}` {
		t.Fatal("missing message limit", err)
	}
	if _, err := first.Send(ctx, mailkit.SendParams{To: []string{"agent:bob"}, Text: "overflow"}); err == nil || err.Error() != mailkit.ErrQueueFull.Error() {
		t.Fatal(err)
	}
	if l, err := first.Read(ctx, requests[0].ID); err != nil || l.Read {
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
	events, err := r.Events.Replay(ctx, "mail-test")
	if err != nil || len(events) != 3 {
		t.Fatal("expected one event per request, notice and reply", events, err)
	}
	for _, event := range events {
		if event.Name != "core.mail.received" {
			t.Fatal(event)
		}
	}
	got, err := r.Mail.List(ctx, Operator, mailkit.ListParams{})
	if err != nil || len(got) != 2 || got[0].IterationID != "first" || got[1].ID != reply.ID || got[1].IterationID != "later" || got[1].InReplyTo != requests[0].ID {
		t.Fatal(got, err)
	}
}

func mailAgent(t *testing.T, r *Runtime, grants []string) AgentConfig {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"Tariboyfile.yaml": "schema_version: 4\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./role.md\n",
		"role.md":          "test",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Images.Build(dir, "test", nil); err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Name: "bob", Image: "test", Harness: "stub", PermissionMode: "default", Capabilities: grants}
	if _, err := r.Agents.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestMailWakeAfterRestart(t *testing.T) {
	ctx := t.Context()
	o := Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	o.Environment = []string{"PATH=" + os.Getenv("PATH"), "TARIBOY_STUB_HARNESS=/bin/true"}
	open := func() *Runtime {
		r, err := Open(o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}
	r := open()
	cfg := mailAgent(t, r, nil)
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	send := func(text string) {
		if _, err := r.Mail.Send(ctx, Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	send("first")
	wake := func() Iteration {
		t.Helper()
		a, err := r.Agents.Get(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		it, err := r.Iterations.launch(ctx, a, "mail", "")
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	if it := wake(); it.ID != "" {
		t.Fatal("mail disabled", it)
	}
	if a, err := r.Agents.Assign(ctx, "bob", "test"); err != nil || len(a.Capabilities) != 1 {
		t.Fatal(a, err)
	}
	it := wake()
	if len(it.Letters) != 1 {
		t.Fatal(it)
	}
	send("later")
	m := r.Mail.forIteration("bob", it.ID)
	for range 2 {
		current, err := m.current(ctx, "agent:bob", 0)
		if err != nil || len(current) != 1 || current[0].Text != "first" || current[0].Read {
			t.Fatal(current, err)
		}
	}
	it.Status = "completed"
	it.EndedAt = time.Now().Add(-31 * time.Second)
	if err := r.Iterations.finish(ctx, it); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = open()
	next := wake()
	if len(next.Letters) != 2 || next.Letters[0] != it.Letters[0] {
		t.Fatal(next)
	}
	for _, id := range next.Letters {
		if _, err := r.Mail.Reply(ctx, "agent:bob", mailkit.ReplyParams{ID: id, Text: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	next.Status = "completed"
	next.EndedAt = it.EndedAt
	if err := r.Iterations.finish(ctx, next); err != nil {
		t.Fatal(err)
	}
	if it := wake(); it.ID != "" {
		t.Fatal(it)
	}
}

func TestLiveGrantChanges(t *testing.T) {
	ctx := t.Context()
	o := Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	o.Environment = []string{"PATH=" + os.Getenv("PATH"), "TARIBOY_STUB_HARNESS=/bin/true"}
	r, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cfg := mailAgent(t, r, nil)
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.launch(ctx, a, "manual", "")
	if err != nil {
		t.Fatal(err)
	}
	m := r.Mail.forIteration("bob", it.ID)
	check := func(want bool) {
		t.Helper()
		_, err := m.current(ctx, "agent:bob", 0)
		grants, e := r.Services.grants(ctx, "bob")
		if (err == nil) != want || e != nil || (len(grants) > 0) != want {
			t.Fatal(want, err, e, grants)
		}
	}
	check(true)
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := r.Agents.Assign(ctx, "bob", "test"); err != nil {
		t.Fatal(err)
	}
	check(false)
	it.Status = "completed"
	it.EndedAt = time.Now()
	if err := r.Iterations.finish(ctx, it); err != nil {
		t.Fatal(err)
	}
	if grants, err := r.Services.grants(ctx, "bob"); err != nil || len(grants) != 1 {
		t.Fatal(grants, err)
	}
}
