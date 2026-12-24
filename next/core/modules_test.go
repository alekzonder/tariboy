package core_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func subscriber(t *testing.T, r *core.Runtime) func() {
	t.Helper()
	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nTARIBOY_TEST_SUBSCRIBER=1 exec %q -test.run='^TestModuleReconnect$'\n", bin)
	if err := os.WriteFile(filepath.Join(dir, "listen"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"name":"sample","version":"1","protocol":1,"binary":"listen","permissions":{"subscriptions":["core.agent.created"]}}`
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		_, err := r.Modules.Install(t.Context(), dir, moduleproto.Permissions{Subscriptions: []string{"core.agent.created"}})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestModuleReconnect(t *testing.T) {
	ctx := t.Context()
	if os.Getenv("TARIBOY_TEST_SUBSCRIBER") == "1" {
		var reg rpckit.Registry
		err := rpckit.Register(&reg, moduleproto.EventMethod, func(ctx context.Context, e moduleproto.Event) (moduleproto.Ack, error) {
			if err := os.Mkdir("seen", 0700); err == nil {
				fmt.Println("pending", e.Name, e.ID)
				<-ctx.Done()
				return moduleproto.Ack{}, ctx.Err()
			}
			fmt.Println("received", e.Name, e.ID)
			return moduleproto.Ack{ID: e.ID}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Fatal(moduleproto.Serve(ctx, "sample", "1", &reg))
	}
	r := runtimeForIteration(t, iterationOptions(t, "true"))
	install := subscriber(t, r)
	install()
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if err := r.Modules.Disable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Events.Replay(ctx, "observer"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}); err != nil {
		t.Fatal(err)
	}
	batch, err := r.Events.Replay(ctx, "observer")
	if err != nil || len(batch) != 1 || batch[0].Name != "core.agent.created" {
		t.Fatal(batch, err)
	}
	wait := func(status string) {
		t.Helper()
		want := fmt.Sprintf("%s core.agent.created %d\n", status, batch[0].ID)
		awaitIteration(t, func() bool {
			logs, err := r.Modules.Logs(ctx, "sample")
			return err == nil && strings.Contains(logs, want)
		})
	}
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	wait("pending")
	if err := r.Modules.Restart(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	wait("received")
	awaitIteration(t, func() bool {
		pending, err := r.Events.Replay(ctx, "module:sample")
		return err == nil && len(pending) == 0
	})
	if err := r.Modules.Uninstall(ctx, "sample", true); err != nil {
		t.Fatal(err)
	}
	if pending, err := r.Events.Replay(ctx, "module:sample"); err != nil || len(pending) != 0 {
		t.Fatal("cursor survived purge", pending, err)
	}
}

func TestModuleMail(t *testing.T) {
	ctx := t.Context()
	r := runtimeForIteration(t, iterationOptions(t, "true"))
	install := subscriber(t, r)
	const address = "module:sample"
	p := mailkit.SendParams{To: []string{address}, Text: "request", Key: "key"}
	send := func() ([]mailkit.Letter, error) { return r.Mail.Send(ctx, core.Operator, p) }
	if _, err := send(); err == nil {
		t.Fatal("accepted unknown recipient")
	}
	install()
	if err := r.Modules.Disable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	first, err := send()
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	if err := r.Modules.Uninstall(ctx, "sample", false); err != nil {
		t.Fatal(err)
	}
	if _, err := send(); err == nil {
		t.Fatal("delivered after uninstall")
	}
	install()
	if got, err := send(); err != nil || len(got) != 1 || !got[0].Duplicate || got[0].ID != first[0].ID {
		t.Fatal("mailbox not retained", got, err)
	}
	if err := r.Modules.Uninstall(ctx, "sample", true); err != nil {
		t.Fatal(err)
	}
	install()
	if got, err := r.Mail.List(ctx, address, mailkit.ListParams{}); err != nil || len(got) != 0 {
		t.Fatal("mail survived purge", got, err)
	}
	if got, err := r.Mail.List(ctx, core.Operator, mailkit.ListParams{Sent: true}); err != nil || len(got) != 1 || got[0].ID != first[0].ID || got[0].Status != "closed" {
		t.Fatal("correspondent history", got, err)
	}
	if got, err := send(); err != nil || len(got) != 1 || got[0].Duplicate || got[0].ID == first[0].ID {
		t.Fatal("old key survived purge", got, err)
	}
}
