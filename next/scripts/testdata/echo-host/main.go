// Exercise optional modules from outside the core dependency graph.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must[T any](v T, err error) T {
	check(err)
	return v
}

func await(ctx context.Context, ready func() bool) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			panic(ctx.Err())
		case <-ticker.C:
		}
	}
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := must(core.Open(core.Options{
		BaseDir: os.Getenv("TARIBOY_BASE_DIR"), RuntimeDir: os.Getenv("TARIBOY_RUNTIME_DIR"),
		ShimBin: "tariboy-shim", MailBin: "tariboy-mail",
	}))
	defer r.Close()
	check(r.Start(ctx))
	for _, path := range []string{"bin/modules/echo", "bin/modules/relay"} {
		m := must(r.Modules.Preview(ctx, path))
		if m.Name == "echo" && (len(m.Commands) != 2 || m.Commands[0].Name != "ping" || m.Commands[0].Method != "messages.ping") {
			panic("missing echo ping command")
		}
		must(r.Modules.Install(ctx, path, m.Permissions))
		check(r.Modules.Enable(ctx, m.Name))
	}
	const ping = "echo.messages.ping"
	const forward = "relay.test.forward"
	for _, method := range []string{ping, forward} {
		data := must(r.Services.Call(ctx, method, json.RawMessage("{}")))
		if fmt.Sprintf("%s", data) != `"pong"` {
			panic(fmt.Sprintf("%s returned %s", method, data))
		}
	}
	checkAgent(ctx, r)
	check(r.Modules.Disable(ctx, "echo"))
	for _, method := range []string{ping, forward} {
		if _, err := r.Services.Call(ctx, method, nil); err == nil {
			panic("disabled service still accessible through " + method)
		}
	}
	if _, err := r.Services.Tool(ctx, "alice", "echo.ping", nil); err == nil || len(must(r.Services.Tools(ctx, "alice"))) != 0 {
		panic("disabled tool still available")
	}
	check(r.Shutdown(ctx))
	fmt.Println("echo host passed")
}

func checkAgent(ctx context.Context, r *core.Runtime) {
	check(os.Mkdir("image", 0700))
	check(os.WriteFile("image/Tariboyfile.yaml", []byte("schema_version: 4\ncapabilities:\n  - name: echo.ping\n  - name: echo.count\n  - name: relay.forward\nprompts:\n  - file: ./role.md\n"), 0600))
	check(os.WriteFile("image/role.md", []byte("ping"), 0600))
	must(r.Images.Build("image", "sample", nil))
	create := func(name string) {
		must(r.Agents.Create(ctx, core.AgentConfig{Name: name, Harness: "stub", PermissionMode: "default", Image: "sample", Capabilities: []string{"echo.ping", "echo.count", "relay.forward"}}))
	}
	// A deleted recipient must not block later greetings during replay.
	check(r.Modules.Disable(ctx, "echo"))
	create("gone")
	check(r.Agents.Remove(ctx, "gone"))
	for _, name := range []string{"alice", "bob"} {
		create(name)
		if name == "alice" {
			check(r.Modules.Enable(ctx, "echo"))
		}
		await(ctx, func() bool {
			return len(must(r.Mail.List(ctx, "agent:"+name, mailkit.ListParams{}))) != 0
		})
		if name == "alice" {
			check(r.Modules.Restart(ctx, "echo"))
		}
	}
	// Bob's greeting shows the restarted subscriber has passed Alice's event.
	letters := must(r.Mail.List(ctx, "agent:alice", mailkit.ListParams{}))
	if len(letters) != 1 || letters[0].Text != "Hello, alice!" || letters[0].From != "module:echo" {
		panic(fmt.Sprintf("unexpected greetings: %+v", letters))
	}
	params := json.RawMessage(`{"steps":3}`)
	tool := must(r.Services.Tool(ctx, "alice", "echo.count", params))
	_, run, err := r.Modules.PrepareOperation(ctx, "echo.messages.count", params)
	check(err)
	result := must(run(ctx, 42, nil))
	if string(result) != `{"count":3}` || string(tool.(json.RawMessage)) != string(result) {
		panic("count results disagree")
	}
	checkIteration(ctx, r)
	check(os.WriteFile("bin/trelay", []byte("#!/bin/sh\nexit 1\n"), 0700))
	checkIteration(ctx, r)
	check(os.Remove("bin/trelay"))
	must(r.Agents.Patch(ctx, core.AgentPatch{Name: "alice", Capabilities: &[]string{"echo.ping", "echo.count"}}))
	if _, err := r.Services.Tool(ctx, "alice", "relay.forward", nil); err == nil {
		panic("revoked client grant remained active")
	}
	checkIteration(ctx, r)
}

func checkIteration(ctx context.Context, r *core.Runtime) {
	it := must(r.Iterations.Start(ctx, "alice"))
	await(ctx, func() bool {
		rows := must(r.Iterations.List(ctx, "alice"))
		if rows[0].Status == "running" {
			return false
		}
		if rows[0].Status != "completed" {
			panic(string(must(r.Iterations.Logs(ctx, it.ID, "stderr"))))
		}
		return true
	})
}
