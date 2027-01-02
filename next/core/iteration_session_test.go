package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func TestPersistentIteration(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	o.MailPolicy = mailkit.DefaultPolicy()
	o.MailPolicy.MaxAttempts, o.MailPolicy.ErrorMaxAttempts = 1, 2
	o.MailPolicy.ErrorRetryDelay = time.Nanosecond
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	cwd := t.TempDir()
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "static instructions"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", ExecutionMode: "session", SessionPolicy: "persistent", CWD: cwd, TimeoutSeconds: 5}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	set := func(mode string) {
		if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte(mode), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(mode, status string) core.Iteration {
		t.Helper()
		set(mode)
		it, err := r.Iterations.Start(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { it, err = r.Iterations.Get(ctx, it.ID); return err == nil && it.Status != "running" })
		if it.Status != status {
			t.Fatal(it)
		}
		return it
	}
	agent := func() core.Agent {
		a, err := r.Agents.Get(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	run("reject", "failed")
	if agent().SessionID != "" || agent().ResetRequired {
		t.Fatal(agent())
	}
	failedTurn := func(reason string) core.Iteration {
		t.Helper()
		it := run(reason, "failed")
		if it.ExitCode == 0 || it.Delivery != "accepted" || it.Reason != reason || agent().SessionID != "native" || agent().ResetRequired {
			t.Fatal(it, agent())
		}
		return it
	}
	mail, err := r.Mail.Send(ctx, core.Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	first := failedTurn("refusal")
	if !slices.Equal(first.Letters, []int64{mail[0].ID}) {
		t.Fatal(first)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if retry := failedTurn("max_tokens"); !slices.Equal(retry.Letters, first.Letters) {
		t.Fatal("missing error retry after restart", retry)
	}
	if exhausted := failedTurn("max_turn_requests"); len(exhausted.Letters) != 0 {
		t.Fatal("exceeded error retry budget", exhausted)
	}
	run("temporary", "failed")
	if agent().SessionID != "native" || agent().ResetRequired {
		t.Fatal(agent())
	}
	if _, err := r.Mail.Send(ctx, core.Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "new letter"}); err != nil {
		t.Fatal(err)
	}
	second := run("", "completed")
	read := func(id string) string {
		b, err := os.ReadFile(filepath.Join(cwd, id))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a, b := read(first.ID), read(second.ID)
	if strings.SplitN(a, "\n", 2)[1] != "static instructions\n\n\n" || strings.SplitN(b, "\n", 2)[1] != "static instructions\n\n\n" || strings.Split(a, "\n")[0] == strings.Split(b, "\n")[0] {
		t.Fatal("wrong prompts or reused access")
	}
	if h, err := r.Iterations.History(ctx, first.ID); err != nil || h.Scope != "session" || len(h.Events) != 1 {
		t.Fatal(h, err)
	}
	if err := r.Iterations.Send(ctx, first.ID, "late"); err == nil {
		t.Fatal("steered completed iteration")
	}
	if logs, err := r.Iterations.Logs(ctx, first.ID, "core"); err != nil || !strings.Contains(string(logs), "failed") || strings.Contains(string(logs), "static") {
		t.Fatal(string(logs), err)
	}
	if ts, err := r.Threads.List(ctx, ""); err != nil || len(ts) != 2 || ts[0].ID != second.ThreadID || first.ThreadID != second.ThreadID || agent().CurrentThreadID != first.ThreadID {
		t.Fatal(ts, err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	run("lost", "failed")
	if agent().Running || !agent().ResetRequired {
		t.Fatal(agent())
	}
	if err := r.Agents.ResetSession(ctx, "bob"); err != nil || agent().Running {
		t.Fatal(err)
	}
	it := run("unknown", "failed")
	if !agent().ResetRequired || !strings.Contains(read(it.ID), "static instructions") {
		t.Fatal(agent())
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if err := r.Agents.Start(ctx, "bob"); err == nil {
		t.Fatal("automatic restart despite uncertainty")
	}
	if _, err := r.Iterations.Start(ctx, "bob"); err == nil {
		t.Fatal("replayed uncertain delivery")
	}
}

func TestFreshIteration(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	cwd := t.TempDir()
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", ExecutionMode: "session", Prompt: "user instructions", CWD: cwd, TimeoutSeconds: 2}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"canceled", "timeout"} {
		updates, stop := r.Events.Subscribe()
		it, err := r.Iterations.StartWithPrompt(ctx, "bob", "this iteration only")
		if err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool {
			data, _ := os.ReadFile(filepath.Join(cwd, it.ID))
			return strings.HasSuffix(string(data), "\nrole\n\nuser instructions\nthis iteration only\n")
		})
		awaitIteration(t, func() bool {
			select {
			case e := <-updates:
				if e.Name != "iteration.output" {
					return false
				}
			default:
				return false
			}
			b, err := r.Iterations.Watch(ctx, it.ID, 0)
			return err == nil && b.Seq > 0 && len(b.Events) > 0 && b.Events[len(b.Events)-1].Text == "live reply"
		})
		stop()
		page, err := r.Agents.Activity(ctx, "")
		if err != nil || len(page.Items) != 1 || page.Next != "" || page.Items[0].Latest == nil || page.Items[0].Latest.ID != it.ID || page.Items[0].Latest.Status != "running" {
			t.Fatal(page, err)
		}
		if status == "timeout" {
			if err = r.Close(); err != nil {
				t.Fatal(err)
			}
			awaitIteration(t, func() bool {
				_, err := os.Stat(filepath.Join(o.BaseDir, "agents", "bob", "iterations", it.ID, "result.json"))
				return err == nil
			})
			r = runtimeForIteration(t, o)
		} else if err = r.Iterations.Cancel(ctx, it.ID); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { got, err := r.Iterations.Get(ctx, it.ID); return err == nil && got.Status == status })
		updated, err := r.Agents.Activity(ctx, "")
		if err != nil || updated.Revision <= page.Revision || updated.Items[0].Latest.Status != status {
			t.Fatal(updated, err)
		}
		if h, err := r.Iterations.History(ctx, it.ID); err != nil || h.Scope != "iteration" {
			t.Fatal(h, err)
		}
	}
}

func TestCodexIterationBinding(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", ExecutionMode: "session", SessionPolicy: "persistent", TimeoutSeconds: 6}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if r.Agents.ResetSession(ctx, "bob") == nil {
		t.Fatal("reset active agent")
	}
	awaitIteration(t, func() bool {
		row, _ := r.Iterations.Get(ctx, it.ID)
		return row.Status == "running" && row.Delivery == "accepted" && row.TurnID == "t2"
	})
	if a, err := r.Agents.Get(ctx, "bob"); err != nil || a.CurrentThreadID != it.ThreadID {
		t.Error("confirmed turn is not current", err)
	}
	checkPage := func() {
		t.Helper()
		page, err := r.Threads.HistoryPage(ctx, it.ThreadID, "", "")
		if err != nil || len(page.Events) != 2 || page.Events[0].Text != "t1" || page.Events[1].Text != "t2" {
			t.Fatal("agent session page", page, err)
		}
	}
	checkPage()
	if err := r.Iterations.Cancel(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		a, _ := r.Agents.Get(ctx, "bob")
		row, _ := r.Iterations.Get(ctx, it.ID)
		return row.Status == "canceled" && a.SessionID == "id1" && !a.ResetRequired
	})
	checkPage()
	if h, err := r.Iterations.History(ctx, it.ID); err != nil || h.Scope != "iteration" || len(h.Events) != 1 || h.Events[0].Text != "t2" {
		t.Fatal(h, err)
	}
}

func iterationCancelDuringHandshake(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin := t.TempDir()
	const script = `#!/usr/bin/env python3
import json,sys,time,os
if sys.argv[1:]==["debug","config","--standalone"]: print(os.environ["OPENCODE_CONFIG_CONTENT"]); sys.exit()
for line in sys.stdin:
 m=json.loads(line)
 def reply(**data): print(json.dumps(dict(id=m["id"],result=data)),flush=True)
 if m["method"]=="initialize":
  open("opening","w").close()
  while not os.path.exists("release"): time.sleep(.01)
  reply(protocolVersion=1,agentCapabilities=dict(loadSession=True))
 elif m["method"]=="session/new": reply(sessionId="new")
 elif m["method"]=="session/prompt":
  open("sent","w").close()
  reply(stopReason="end_turn")
`
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	cwd := t.TempDir()
	var r *core.Runtime
	checkStarting := func(id string) {
		t.Helper()
		th, err := r.Threads.Get(ctx, id)
		if err != nil || th.Status != "starting" {
			t.Error("not starting", th.Status, err)
		}
		batch, err := r.Threads.Watch(ctx, id, "", 0)
		if err != nil || batch.RunID == "" || batch.RunID != th.RunID || batch.Gap || len(batch.Events) != 0 {
			t.Error("startup watch", batch, err)
		}
	}
	o.Prepare = func(ctx context.Context, _ core.Agent, run string) (map[string]string, error) {
		it, err := r.Iterations.Get(ctx, run)
		if err != nil {
			return nil, err
		}
		checkStarting(it.ThreadID)
		return nil, nil
	}
	r = runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", ExecutionMode: "session", SessionPolicy: "persistent", TimeoutSeconds: 6, CWD: cwd}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { _, err := os.Stat(filepath.Join(cwd, "opening")); return err == nil })
	checkStarting(it.ThreadID)
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { it, err = r.Iterations.Get(ctx, it.ID); return err == nil && it.Status != "running" })
	if err := os.WriteFile(filepath.Join(cwd, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if it.Status != "canceled" || it.Delivery != "unsent" {
		t.Fatal(it)
	}
	if _, err := os.Stat(filepath.Join(cwd, "sent")); !os.IsNotExist(err) {
		t.Fatal("prompt sent after stop")
	}
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil || a.ResetRequired || a.SessionID != "" {
		t.Fatal(a, err)
	}
}

func iterationSteerAfterRestart(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte("steer"), 0600); err != nil {
		t.Fatal(err)
	}
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", ExecutionMode: "session", CWD: cwd, TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { _, err := os.Stat(filepath.Join(cwd, it.ID)); return err == nil })
	if _, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "bob", ExecutionMode: new("exec")}); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	awaitIteration(t, func() bool {
		st, err := r.Iterations.Status(ctx, it.ID)
		return err == nil && st.IterationID == it.ID && st.Running && st.PID > 0 && st.StartedAt == it.StartedAt.Format(time.RFC3339Nano)
	})
	if err := r.Iterations.Send(ctx, it.ID, "steer"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		row, err := r.Iterations.Get(ctx, it.ID)
		return err == nil && row.Status == "completed" && row.SessionID == "native"
	})
	if err := r.Iterations.Send(ctx, it.ID, "late"); err == nil {
		t.Fatal("late input")
	}
}

func TestCodexIterationFailure(t *testing.T) {
	const message = "The 'gpt-6.2-terra' model is not supported when using Codex with a ChatGPT account."
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	var daemon bytes.Buffer
	o.Logger = slog.New(slog.NewTextHandler(&daemon, nil))
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", Model: "gpt-6.2-terra", ExecutionMode: "session", TimeoutSeconds: 6}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Events.Replay(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	started, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		_, err := os.Stat(filepath.Join(o.BaseDir, "agents", "bob", "iterations", started.ID, "result.json"))
		return err == nil
	})
	for range 2 {
		r = runtimeForIteration(t, o)
		it, err := r.Iterations.Get(ctx, started.ID)
		if err != nil || it.Status != "failed" || it.Reason != "failed" || it.ExitCode != -1 || it.Delivery != "accepted" || it.ErrorCode != "model_not_found" || it.ErrorMessage != message {
			t.Fatal(it, err)
		}
		for _, stream := range []string{"shim", "core", ""} {
			data, err := r.Iterations.Logs(ctx, it.ID, stream)
			if err != nil || !strings.Contains(string(data), "model_not_found  "+message) || strings.Contains(string(data), "private details") {
				t.Fatal(string(data), err)
			}
		}
		list, err := r.Iterations.List(ctx, "bob")
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		page, err := r.Iterations.ListPage(ctx, "bob", "")
		if err != nil || len(page) != 1 {
			t.Fatal(page, err)
		}
		events, err := r.Events.Replay(ctx, "test")
		if err != nil || len(events) == 0 {
			t.Fatal(events, err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		public, err := json.Marshal([]any{list, page, events, daemon.String()})
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"error_code", "error_message", "model_not_found", message, "private details"} {
			if strings.Contains(string(public), private) {
				t.Fatal(string(public))
			}
		}
	}
}

func TestCodexIterationLegacyRecord(t *testing.T) {
	var it core.Iteration
	if err := json.Unmarshal([]byte(`{"id":"old","status":"failed","reason":"failed","harness":"codex","execution_mode":"session"}`), &it); err != nil || it.Status != "failed" || it.ErrorCode != "" || it.ErrorMessage != "" {
		t.Fatal(it, err)
	}
}

func TestPinnedMCPThroughShim(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "basic", nil); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "tools"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "tools", "my server"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const role = `schema_version: 5
from: basic
mcp:
  - name: example
    dir: ./tools
    command: ./my server
    args: ["--prefix", 'private "value"']
`
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte(role), 0600); err != nil {
		t.Fatal(err)
	}
	img, err := r.Images.Build(source, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	info, err := r.Images.Inspect("demo")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(info)
	if err != nil || len(info.MCP) != 1 || info.MCP[0].Name != "example" || info.MCP[0].Command != "my server" ||
		bytes.Contains(data, []byte("private")) || bytes.Contains(data, []byte(o.BaseDir)) {
		t.Fatalf("inspect: %s %v", data, err)
	}
	cwd := t.TempDir()
	capture := filepath.Join(cwd, "mcp")
	trace := filepath.Join(cwd, "history-methods")
	if err := os.WriteFile(trace, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "unsupported", Image: "demo", Harness: "stub", PermissionMode: "default"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Iterations.Start(ctx, "unsupported"); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal("expected MCP refusal before launching stub", err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", SessionPolicy: "persistent", CWD: cwd, TimeoutSeconds: 5, Capabilities: []string{"mail"}}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(o.BaseDir, "images", "snapshots", img.Digest, "mcp", "example", "my server")
	for i, ref := range []string{"demo", "demo", "basic"} {
		a, err := r.Agents.Assign(ctx, cfg.Name, ref)
		if err != nil || a.ExecutionMode != "session" || !slices.Equal(a.Capabilities, []string{"mail"}) || a.SessionID != []string{"", "native", ""}[i] {
			t.Fatal(a, err)
		}
		if ref == "basic" {
			if _, err := r.Iterations.Start(ctx, cfg.Name); err == nil {
				t.Fatal("resumed with a changed image")
			}
			if err := r.Agents.ResetSession(ctx, cfg.Name); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(capture, nil, 0600); err != nil {
			t.Fatal(err)
		}
		it, err := r.Iterations.Start(ctx, cfg.Name)
		if err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { it, err = r.Iterations.Get(ctx, it.ID); return err == nil && it.Status != "running" })
		if it.Status != "completed" || it.SessionID != "native" {
			t.Fatal(it)
		}
		raw, err := os.ReadFile(capture)
		var servers []harnesskit.MCPServer
		if err != nil || json.Unmarshal(raw, &servers) != nil || servers == nil {
			t.Fatal(string(raw), err)
		}
		if ref == "basic" {
			if len(servers) != 0 {
				t.Fatal("stale MCP server after reassignment")
			}
		} else if len(servers) != 1 || servers[0].Name != "tb_example" || servers[0].Command != command || !slices.Equal(servers[0].Args, []string{"--prefix", `private "value"`}) {
			t.Fatal(servers)
		}
	}
	methods, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	opens := slices.DeleteFunc(strings.Fields(string(methods)), func(m string) bool {
		return m != "session/new" && m != "session/load"
	})
	if !slices.Equal(opens, []string{"session/new", "session/load", "session/new"}) {
		t.Fatalf("unexpected session methods: %v", opens)
	}
}

func TestSessionBindingsByAgent(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, err := filepath.Abs("internal/testdata")
	if err != nil {
		t.Fatal(err)
	}
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	for _, harness := range []string{"codex", "opencode"} {
		var runs []core.Iteration
		for _, suffix := range []string{"a", "b"} {
			name := harness + "-" + suffix
			dir := t.TempDir()
			for file, data := range map[string]string{"session-id": name, "mode": "refusal"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := core.AgentConfig{Name: name, Harness: harness, PermissionMode: "default", CWD: dir, Image: "demo", SessionPolicy: "persistent", TimeoutSeconds: 10}
			if harness == "codex" {
				cfg.Model = "gpt-6.2-terra"
			}
			if _, err := r.Agents.Create(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			it, err := r.Iterations.Start(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			runs = append(runs, it)
		}
		for _, it := range runs {
			awaitIteration(t, func() bool { row, err := r.Iterations.Get(ctx, it.ID); return err == nil && row.Status != "running" })
			a, err := r.Agents.Get(ctx, it.Agent)
			if err != nil || a.SessionID != it.Agent || a.ResetRequired {
				t.Fatal(it.Agent, a.SessionID, err)
			}
			thread, err := r.Threads.Get(ctx, it.ThreadID)
			if err != nil || thread.HistoryAction != "read" || thread.CanFork != (harness == "codex") {
				t.Fatal("completed agent actions", thread.HistoryAction, thread.CanFork, err)
			}
			h, err := r.Iterations.History(ctx, it.ID)
			want := it.Agent
			if harness == "codex" {
				want = "turn-" + it.Agent
			}
			if err != nil || len(h.Events) != 1 || h.Events[0].Text != want {
				t.Fatal(it.Agent, h, err)
			}
		}
	}
}

func TestLivePersistentSettings(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	for _, ref := range []string{"demo", "other"} {
		if _, err := r.Images.Build(project(t, ref), ref, nil); err != nil {
			t.Fatal(err)
		}
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", SessionPolicy: "persistent", TimeoutSeconds: 15}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	start := func() core.Iteration {
		t.Helper()
		it, err := r.Iterations.Start(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, it.ID); return row.Delivery == "accepted" })
		return it
	}
	finish := func(it core.Iteration, wantID string) {
		t.Helper()
		cancelAndAwaitIteration(t, r, it.ID)
		a, err := r.Agents.Get(ctx, "bob")
		if err != nil || a.SessionID != wantID || a.ResetRequired || a.Prompt != "updated" {
			t.Fatal(a, err)
		}
		row, err := r.Iterations.Get(ctx, it.ID)
		if err != nil || row.SessionID != "id1" || row.CWD != it.CWD || row.Digest != it.Digest {
			t.Fatal(row, err)
		}
	}
	patch := func(p core.AgentPatch) core.Agent {
		t.Helper()
		p.Name = "bob"
		a, err := r.Agents.Patch(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := start()
	patch(core.AgentPatch{Prompt: new("updated"), Effort: new("low"), TimeoutSeconds: new(20)})
	finish(first, "id1")
	second := start()
	if second.SessionID != "id1" {
		t.Fatal(second)
	}
	cwd := t.TempDir()
	patch(core.AgentPatch{CWD: &cwd})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	finish(second, "id1")
	third := start()
	if third.CWD != cwd || third.SessionID != "id1" {
		t.Fatal(third)
	}
	if _, err := r.Agents.Assign(ctx, "bob", "other"); err != nil {
		t.Fatal(err)
	}
	finish(third, "")
	if _, err := r.Iterations.Start(ctx, "bob"); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatal(err)
	}
	if a, err := r.Agents.Assign(ctx, "bob", "demo"); err != nil || a.SessionID != "id1" {
		t.Fatal(a, err)
	}
	fourth := start()
	patch(core.AgentPatch{SessionPolicy: new("fresh")})
	finish(fourth, "")
	fresh := start()
	if fresh.SessionID != "" {
		t.Fatal(fresh)
	}
	finish(fresh, "")
	if a := patch(core.AgentPatch{SessionPolicy: new("persistent"), PermissionMode: new("deny")}); a.SessionID != "id1" {
		t.Fatal(a)
	}
	a := patch(core.AgentPatch{ExecutionMode: new("exec")})
	if a.SessionPolicy != "fresh" || a.PermissionMode != "deny" || a.SessionID != "" {
		t.Fatal(a)
	}
	patch(core.AgentPatch{ExecutionMode: new("session"), SessionPolicy: new("persistent"), Harness: new("opencode"), PermissionMode: new("default")})
	if _, err := r.Iterations.Start(ctx, "bob"); err == nil || !strings.Contains(err.Error(), "harness") {
		t.Fatal(err)
	}
	if a := patch(core.AgentPatch{Harness: new("codex")}); a.SessionID != "id1" {
		t.Fatal(a)
	}
}

func TestSteerDuringStartup(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte("steer"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", CWD: cwd, TimeoutSeconds: 6}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Iterations.Send(ctx, it.ID, "steer"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { row, _ := r.Iterations.Get(ctx, it.ID); return row.Status == "completed" })
}

func TestIterationForwardsExecutionMode(t *testing.T) {
	for _, mode := range []string{"exec", "tmux", "session"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "tmux" {
				if _, err := exec.LookPath("tmux"); err != nil {
					t.Skip("tmux unavailable")
				}
			}
			o := iterationOptions(t, "exit 1")
			bin, _ := filepath.Abs("internal/testdata")
			o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
			o.ShimBin = filepath.Join(o.RuntimeDir, "capture")
			if err := os.WriteFile(o.ShimBin, []byte(`#!/bin/sh
cat > "$HOME/config.tmp" && mv "$HOME/config.tmp" "$HOME/config"
`), 0700); err != nil {
				t.Fatal(err)
			}
			r := runtimeForIteration(t, o)
			if _, err := r.Images.Build(project(t, "instructions"), "demo", nil); err != nil {
				t.Fatal(err)
			}
			cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", ExecutionMode: mode}
			if mode == "session" {
				cfg.Harness, cfg.PermissionMode = "codex", "auto-review"
			}
			if _, err := r.Agents.Create(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			it, err := r.Iterations.StartWithPrompt(t.Context(), "bob", "input")
			if err != nil {
				t.Fatal(err)
			}
			var c shim.SessionConfig
			awaitIteration(t, func() bool {
				data, err := os.ReadFile(filepath.Join(o.RuntimeDir, "config"))
				return err == nil && json.Unmarshal(data, &c) == nil
			})
			if c.Config.Mode != mode || c.Run != it.ID || c.Config.PermissionMode != cfg.PermissionMode {
				t.Fatalf("shim got mode %q, run %q, permission %q", c.Config.Mode, c.Run, c.Config.PermissionMode)
			}
			if mode == "session" {
				if !strings.HasSuffix(c.Prompt, "input") || c.Config.PromptPath != "" || c.Config.SessionID != "" || c.Policy != "fresh" {
					t.Fatal("expected a fresh session with inline input")
				}
			} else if data, err := os.ReadFile(c.Config.PromptPath); err != nil || !bytes.HasSuffix(data, []byte("input")) || c.Prompt != "" || c.Config.SessionID != it.ID {
				t.Fatal("expected a per-run process prompt file", err)
			}
		})
	}
}

func TestIterationAskRecovery(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", Model: "review", ExecutionMode: "session", PermissionMode: "ask", TimeoutSeconds: 3}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"completed", "canceled", "timeout"} {
		it, err := r.Iterations.Start(ctx, cfg.Name)
		if err != nil {
			t.Fatal(err)
		}
		var pending []harnesskit.Event
		awaitIteration(t, func() bool {
			out, err := r.Iterations.SessionOutput(ctx, it.ID)
			pending = out.Permissions
			return err == nil && len(pending) == 2
		})
		first, second := pending[0].PermissionID, pending[1].PermissionID
		if first == second || len(pending[0].Options) != 2 || pending[0].Detail != "$ pwd" {
			t.Fatal(pending)
		}
		switch status {
		case "completed":
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			r = runtimeForIteration(t, o)
			if err := r.Iterations.Respond(ctx, it.ID, first, "allow_session"); !errors.Is(err, harnesskit.ErrInvalid) {
				t.Fatal("unoffered choice", err)
			}
			if err := r.Iterations.Respond(ctx, it.ID, first, "allow"); err != nil {
				t.Fatal(err)
			}
			if err := r.Iterations.Respond(ctx, it.ID, first, "allow"); !errors.Is(err, harnesskit.ErrInvalid) {
				t.Fatal("duplicate response", err)
			}
			out, err := r.Iterations.SessionOutput(ctx, it.ID)
			if err != nil || len(out.Permissions) != 1 || out.Permissions[0].PermissionID != second {
				t.Fatal(out, err)
			}
			if err := r.Iterations.Respond(ctx, it.ID, second, "deny"); err != nil {
				t.Fatal(err)
			}
		case "canceled":
			if err := r.Iterations.Cancel(ctx, it.ID); err != nil {
				t.Fatal(err)
			}
			if err := r.Iterations.Respond(ctx, it.ID, first, "allow"); err == nil {
				t.Fatal("answered after cancel")
			}
		}
		awaitIteration(t, func() bool { row, err := r.Iterations.Get(ctx, it.ID); return err == nil && row.Status == status })
		if err := r.Iterations.Respond(ctx, it.ID, first, "allow"); err == nil {
			t.Fatal("answered after", status)
		}
	}
}
