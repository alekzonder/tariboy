package core_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func project(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	for path, data := range map[string]string{
		"Tariboyfile.yaml": "schema_version: 4\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./hello.md\nskills:\n  - dir: ./skills/test\n",
		"hello.md":         body, "skills/test/SKILL.md": "---\nname: test\ndescription: Help with this test.\n---\nOK\n",
	} {
		f := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestAgentAndMail(t *testing.T) {
	ctx := context.Background()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	im, err := r.Images.Build(project(t, "hello"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"})
	if err != nil || a.Digest != im.Digest {
		t.Fatal(a, err)
	}
	if _, err := r.Mail.Send(ctx, "operator:local", mailkit.SendParams{To: []string{"agent:bob", "agent:absent"}, Text: "rollback"}); err == nil {
		t.Fatal("missing recipient")
	}
	until := time.Now()
	p := mailkit.SendParams{To: []string{"agent:bob"}, Text: "hi", Deadline: &until, Key: "one"}
	for range 2 {
		if _, err := r.Mail.Send(ctx, "operator:local", p); err != nil {
			t.Fatal(err)
		}
	}
	inbox, err := r.Mail.List(ctx, "agent:bob", mailkit.ListParams{})
	if err != nil || len(inbox) != 1 {
		t.Fatal(inbox, err)
	}
	if _, err := r.Mail.Read(ctx, "operator:local", inbox[0].ID); err == nil {
		t.Fatal("read recipient copy")
	}
	// Start the expiry loop only after checking the original delivery.
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		notices, err := r.Mail.List(ctx, "operator:local", mailkit.ListParams{})
		if err != nil {
			t.Fatal(err)
		}
		if len(notices) == 1 && notices[0].Kind == "deadline" {
			break
		}
		if time.Now().After(until.Add(4 * time.Second)) {
			t.Fatal(notices)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
}

func TestImageRequirementsAndAgentEvents(t *testing.T) {
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Images.Build(project(t, "prompt"), "test", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "test", Harness: "invalid"}
	if _, err := r.Agents.Create(ctx, cfg); err == nil {
		t.Fatal("unrecognized harness")
	}
	cfg.Harness, cfg.PermissionMode = "stub", "default"
	cfg.Capabilities = []string{"undeclared"}
	if _, err := r.Agents.Create(ctx, cfg); err == nil {
		t.Fatal("unexpected grants")
	}
	sub, stop := r.Events.Subscribe()
	defer stop()
	cfg.Capabilities = []string{"mail"}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sub:
		if event.Name != "core.agent.created" {
			t.Fatal(event)
		}
		if _, err := r.Agents.Get(ctx, "bob"); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("no creation event")
	}
}

func TestUpdateUsesPinnedCapabilitiesAfterTagRemoval(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	r, err := core.Open(core.Options{BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	im, err := r.Images.Build(project(t, "prompt"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "test", Harness: "stub", PermissionMode: "default", Capabilities: []string{"mail"}}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	// Simulate external tag loss. Shared stores protect daemon tags.
	if err := os.Remove(filepath.Join(base, "images", "names", "test", "tags", "latest")); err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities = nil
	a, err := r.Agents.Update(ctx, cfg)
	if err != nil || len(a.Capabilities) != 0 || a.Digest != im.Digest {
		t.Fatalf("revoke: %+v %v", a, err)
	}
	cfg.Capabilities = []string{"undeclared"}
	if _, err := r.Agents.Update(ctx, cfg); err == nil {
		t.Fatal("granted undeclared capability")
	}
	cfg.Capabilities = []string{"mail"}
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPatch(t *testing.T) {
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Images.Build(project(t, "prompt"), "test", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "test", Harness: "codex", PermissionMode: "default", ExecutionMode: "session", Capabilities: []string{"mail"}}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	a, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "bob", Interactive: new(true), Prompt: new("hello")})
	if err != nil || a.ExecutionMode != "tmux" || len(a.Capabilities) != 1 {
		t.Fatal(a, err)
	}
	for _, patch := range []core.AgentPatch{
		{Name: "bob", IntervalSeconds: new(-1), Model: new("bad")},
		{Name: "bob", TimeoutSeconds: new(-1), Model: new("bad")},
	} {
		if _, err := r.Agents.Patch(ctx, patch); err == nil {
			t.Fatal("accepted negative duration", patch)
		}
	}
	b, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "bob", ExecutionMode: new("session"), Capabilities: &[]string{}})
	if err != nil || b.ExecutionMode != "session" || b.Interactive || len(b.Capabilities) != 0 || b.Model != "" {
		t.Fatal(b, err)
	}
	saved, err := r.Agents.Get(ctx, "bob")
	if err != nil || saved.Prompt != "hello" {
		t.Fatal(saved, err)
	}
	if _, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "bob", Prompt: new("")}); err != nil {
		t.Fatal(err)
	}
	saved, err = r.Agents.Get(ctx, "bob")
	if err != nil || saved.Prompt != "" {
		t.Fatal(saved, err)
	}
}

func TestSharedPinnedAgents(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "echo \"$TARIBOY_SKILLS_DIR\"; cat \"$1\"")
	r := runtimeForIteration(t, o)
	im, err := r.Images.Build(project(t, "original"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: name, Harness: "stub", PermissionMode: "default", Image: "demo"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Images.Build(project(t, "changed"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	skills := filepath.Join(o.BaseDir, "images", "snapshots", im.Digest, "skills")
	file := filepath.Join(skills, "test", "SKILL.md")
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		it, err := r.Iterations.Start(ctx, name)
		if err != nil || it.Digest != im.Digest {
			t.Fatal(it, err)
		}
		awaitIteration(t, func() bool { run, err := r.Iterations.Get(ctx, it.ID); return err == nil && !run.EndedAt.IsZero() })
		dir := filepath.Join(o.BaseDir, "agents", name)
		output, err := os.ReadFile(filepath.Join(dir, "iterations", it.ID, "logs", "harness.stdout.log"))
		if err != nil || strings.TrimSpace(string(output)) != skills+"\noriginal" {
			t.Fatal(string(output), err)
		}
		for _, sub := range []string{"image", "images"} {
			if _, err := os.Stat(filepath.Join(dir, sub)); !os.IsNotExist(err) {
				t.Fatal("private copy", sub, err)
			}
		}
		if name == "alice" {
			if err := r.Agents.Remove(ctx, name); err != nil {
				t.Fatal(err)
			}
		}
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("snapshot replaced", err)
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, after.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Iterations.Start(ctx, "bob"); err == nil {
		t.Fatal("launched with corrupted skill")
	}
}

func TestAgentExecutionDefaults(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, harness, mode string
		interactive         bool
		want                string
	}{
		{"default", "codex", "", false, "session"},
		{"claude", "claude", "", false, "session"},
		{"opencode", "opencode", "", false, "session"},
		{"stub", "stub", "", false, "exec"},
		{"cursor", "cursor", "", false, "exec"},
		{"interactive", "codex", "", true, "tmux"},
		{"exec", "codex", "exec", false, "exec"},
		{"tmux", "codex", "tmux", false, "tmux"},
	}
	for _, tc := range tests {
		cfg := core.AgentConfig{Name: tc.name, Harness: tc.harness, PermissionMode: "default", Image: "demo", ExecutionMode: tc.mode, Interactive: tc.interactive}
		a, err := r.Agents.Create(ctx, cfg)
		if err != nil || a.ExecutionMode != tc.want || a.SessionPolicy != "fresh" {
			t.Errorf("create %s: %+v %v", tc.name, a, err)
		}
		cfg.Model, cfg.ExecutionMode = "other", ""
		if a, err = r.Agents.Update(ctx, cfg); err != nil || a.ExecutionMode != tc.want {
			t.Errorf("update %s: %+v %v", tc.name, a, err)
		}
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "unsupported", Image: "demo", Harness: "stub", PermissionMode: "default", ExecutionMode: "session"}); err == nil {
		t.Fatal("accepted unsupported session")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	for _, tc := range tests {
		a, err := r.Agents.Get(ctx, tc.name)
		if err != nil || a.ExecutionMode != tc.want || a.SessionPolicy != "fresh" || a.Model != "other" {
			t.Errorf("restart %s: %+v %v", tc.name, a, err)
		}
	}
	a, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "default", Interactive: new(false)})
	if err != nil || a.ExecutionMode != "exec" {
		t.Fatal(a, err)
	}
}

func TestImageChangeGrants(t *testing.T) {
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, name := range []string{"a", "b"} {
		if _, err := r.Images.Build(project(t, name), name, nil); err != nil {
			t.Fatal(err)
		}
	}
	a, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "a", Harness: "stub", PermissionMode: "default"})
	if err != nil || len(a.Capabilities) != 1 {
		t.Fatal(a, err)
	}
	b, err := r.Agents.Patch(ctx, core.AgentPatch{Name: "bob", Image: new("b"), Capabilities: &[]string{}})
	if err != nil || len(b.Capabilities) != 0 {
		t.Fatal(b, err)
	}
	b.Image = "a"
	a, err = r.Agents.Update(ctx, b.Config)
	if err != nil || len(a.Capabilities) != 1 {
		t.Fatal(a, err)
	}
}

func TestAgentPermissionPolicy(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode"}
	if _, err := r.Agents.Create(ctx, cfg); err == nil {
		t.Fatal("unavailable default accepted")
	}
	cfg.Harness = "codex"
	a, err := r.Agents.Create(ctx, cfg)
	if err != nil || a.PermissionMode != "auto-review" {
		t.Fatal(a, err)
	}
	for _, p := range []core.AgentPatch{{Harness: new("opencode")}, {PermissionMode: new("ask"), ExecutionMode: new("exec")}} {
		p.Name = cfg.Name
		if _, err = r.Agents.Patch(ctx, p); err == nil {
			t.Fatal("accepted incompatible patch")
		}
	}
	a, err = r.Agents.Patch(ctx, core.AgentPatch{Name: cfg.Name, Model: new("demo")})
	if err != nil || a.Harness != "codex" || a.PermissionMode != "auto-review" {
		t.Fatal(a, err)
	}
}
