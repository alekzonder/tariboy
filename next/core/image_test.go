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

func TestImageFromThread(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = []string{"HOME=" + home, "PATH=" + bin + ":/bin:/usr/bin", "TOKEN=private-value"}
	r := runtimeForIteration(t, o)
	for name, dir := range map[string]string{"personal": filepath.Join(home, ".codex", "skills"), "local": filepath.Join(cwd, ".agents", "skills"), "private": filepath.Join(cwd, ".agents", "skills"), "token": filepath.Join(cwd, ".agents", "skills")} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: Check changes\n---\n"
		if name == "private" {
			body += "See /tmp/attachment"
		} else if name == "token" {
			body += "TOKEN=private-value"
		}
		if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	review, tools := testResources(t, r)
	th, err := r.Threads.CreateWithEnvironment(ctx, core.ThreadConfig{CWD: cwd, Harness: "codex", Title: "conversation /tmp/attachment", PermissionMode: "default"}, &core.EnvironmentChange{Add: []core.ResourceRef{review, tools}, ApprovedMCP: []core.ResourceRef{tools}})
	if err != nil {
		t.Fatal(err)
	}
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Native) != 4 {
		t.Fatal(env, err)
	}
	req := core.ImageDraftRequest{ID: th.ID, Name: "child", Instructions: "Review changes.", Resources: []core.ResourceRef{review, tools}}
	draft, err := r.FixtureProvider().ImageFromThread(ctx, req)
	if err != nil || len(draft.Files) != 4 {
		t.Fatal(draft, err)
	}
	for _, item := range env.Native {
		req.Resources = append(req.Resources, item.Ref)
	}
	draft, err = r.FixtureProvider().ImageFromThread(ctx, req)
	if err != nil || len(draft.Files) != 6 || !strings.Contains(strings.Join(draft.Exclusions, " "), "private") || !strings.Contains(strings.Join(draft.Exclusions, " "), "token") {
		t.Fatal(draft, err)
	}
	for _, f := range draft.Files {
		for _, secret := range []string{"conversation", "/tmp/", home, cwd, "TOKEN", "private-value", "approved_mcp", "permission_mode"} {
			if strings.Contains(f.Path+f.Content, secret) {
				t.Fatal(f)
			}
		}
	}
	saved, err := r.FixtureProvider().Save(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	img, err := r.FixtureProvider().Build(ctx, saved.Ref, "test", "trial", "", false, nil)
	if err != nil || len(img.Skills) != 3 || len(img.MCP) != 1 {
		t.Fatal(img, err)
	}
	if _, err := r.FixtureProvider().Build(ctx, saved.Ref, "test", "trial", "", false, nil); err == nil {
		t.Fatal("cached build accepted occupied tag")
	}
	req.Resources[0].Revision = "wrong"
	if _, err := r.FixtureProvider().ImageFromThread(ctx, req); err == nil {
		t.Fatal("unselected ref accepted")
	}
	req.Resources[0] = review
	if err := os.Remove(filepath.Join(o.BaseDir, "modules", "sample", "data", "library", review.Path, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FixtureProvider().ImageFromThread(ctx, req); err == nil {
		t.Fatal("draft accepted missing skill")
	}
	req.Resources = nil
	req.Instructions = "read /etc/hosts"
	if _, err := r.FixtureProvider().ImageFromThread(ctx, req); err == nil {
		t.Fatal("accepted host path")
	}
}

func TestImageFromThreadParent(t *testing.T) {
	ctx := t.Context()
	r := runtimeForIteration(t, iterationOptions(t, "exit 0"))
	parent, err := r.Images.Build(project(t, "role"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartInThread(ctx, "bob", "private conversation", "")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { done, _ := r.Iterations.Get(ctx, it.ID); return done.Status != "running" })
	moved, err := r.Images.Build(project(t, "changed"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := r.FixtureProvider().ImageFromThread(ctx, core.ImageDraftRequest{ID: it.ThreadID, Name: "test", Instructions: "Extra"})
	if err != nil || !strings.Contains(draft.Files[0].Content, "sha256:"+parent.Digest) {
		t.Fatal(draft, err)
	}
	saved, err := r.FixtureProvider().Save(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"", parent.Digest} {
		if _, err := r.FixtureProvider().Build(ctx, saved.Ref, "demo", "latest", expected, false, nil); err == nil {
			t.Fatal("replaced without confirmation")
		}
	}
	img, err := r.FixtureProvider().Build(ctx, saved.Ref, "demo", "latest", moved.Digest, false, nil)
	if err != nil || len(img.Skills) != 1 || img.Digest == parent.Digest {
		t.Fatal(img, err)
	}
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil || a.Digest != parent.Digest {
		t.Fatal(a, err)
	}
}

func TestLibraryBuildConfinement(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	r := runtimeForIteration(t, o)
	root := filepath.Join(o.BaseDir, "modules", "sample", "data", "library", "images")
	for name, body := range map[string]string{"child": "from: ../base\n", "base": "prompts: [{file: /etc/hosts}]\n"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page, err := r.FixtureProvider().List(ctx, core.LibraryQuery{SourceID: "my", Query: "child"})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	ref := page.Entries[0].Ref
	if _, err := r.FixtureProvider().Build(ctx, ref, "child", "test", "", false, nil); err == nil {
		t.Fatal("inherited outside path")
	}
	metadata := filepath.Join(o.BaseDir, "modules", "sample", "data", "library", ".git")
	if err := os.MkdirAll(metadata, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadata, "config"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	body := "schema_version: 4\nprompts: [{file: " + filepath.Join(metadata, "config") + "}]\n"
	if err := os.WriteFile(filepath.Join(root, "base", "Tariboyfile.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FixtureProvider().Build(ctx, ref, "child", "test", "", false, nil); err == nil {
		t.Fatal("inherited private Git metadata")
	}
	if err := os.WriteFile(filepath.Join(root, "base", "Tariboyfile.yaml"), []byte("schema_version: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	page, err = r.FixtureProvider().List(ctx, core.LibraryQuery{SourceID: "my", Query: "child"})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	ref = page.Entries[0].Ref
	for _, tag := range []string{"trial", "other"} {
		if _, err := r.FixtureProvider().Build(ctx, ref, "child", tag, "", false, nil); err != nil {
			t.Fatal("valid sibling parent", err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "child", "Tariboyfile.yaml"), []byte("schema_version: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FixtureProvider().Build(ctx, ref, "child", "test", "", false, nil); err == nil {
		t.Fatal("stale revision")
	}
}

func TestLibraryBuildRevisionRace(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	r := runtimeForIteration(t, o)
	saved, err := r.FixtureProvider().Save(ctx, core.ResourceDraft{SourceID: "my", Kind: "image-source", Name: "child", Files: []core.ResourceFile{
		{Path: "Tariboyfile.yaml", Content: "schema_version: 4\nprompts: [{file: ./instructions.md}]\n"},
		{Path: "instructions.md", Content: "Reviewed"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	_, err = r.FixtureProvider().Build(ctx, saved.Ref, "child", "trial", "", false, func(p core.ImageProgress) {
		if changed {
			return
		}
		changed = true
		if e := os.WriteFile(filepath.Join(o.BaseDir, "modules", "sample", "data", "library", saved.Ref.Path, "instructions.md"), []byte("unreviewed"), 0600); e != nil {
			t.Fatal(e)
		}
	})
	if err == nil || !changed {
		t.Fatal("built a different revision", err)
	}
	if _, err := r.Images.Inspect("child:trial"); err == nil {
		t.Fatal("published changed revision")
	}
}

func TestLibraryBuildSiblingRevision(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	r := runtimeForIteration(t, o)
	put := func(path, body string) {
		t.Helper()
		file := filepath.Join(o.BaseDir, "modules", "sample", "data", "library", path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	parent := "schema_version: 4\nskills: [{dir: ../../skills/demo}]\nprompts: [{file: ./prompt.md}]\n"
	skill := "---\nname: demo\ndescription: Help\n---\n"
	put("images/base/Tariboyfile.yaml", parent)
	put("images/base/prompt.md", "Initial")
	put("skills/demo/SKILL.md", skill+"Initial")
	draft := core.ResourceDraft{SourceID: "my", Kind: "image-source", Name: "child", Files: []core.ResourceFile{{Path: "Tariboyfile.yaml", Content: "schema_version: 4\nfrom: ../base\n"}}}
	child, err := r.FixtureProvider().Save(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.FixtureProvider().Build(ctx, child.Ref, "child", "valid", "", false, nil); err != nil {
		t.Fatal(err)
	}
	draft.Path, draft.ExpectedRevision = child.Ref.Path, child.Ref.Revision
	draft.Files = append(draft.Files, core.ResourceFile{Path: "ROLE.md", Content: "Updated"})
	child, err = r.FixtureProvider().Save(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	for i, change := range []struct{ path, body string }{
		{"images/base/Tariboyfile.yaml", parent + "capabilities: [{name: mail}]\n"},
		{"images/base/prompt.md", "New"},
		{"skills/demo/SKILL.md", skill + "New"},
	} {
		put(change.path, change.body)
		tag := []string{"parent", "prompt", "skill"}[i]
		if _, err := r.FixtureProvider().Build(ctx, child.Ref, "child", tag, "", false, nil); err == nil {
			t.Error("accepted changed " + tag)
		}
		if _, err := r.Images.Inspect("child:" + tag); err == nil {
			t.Error("published changed " + tag)
		}
		page, err := r.FixtureProvider().List(ctx, core.LibraryQuery{SourceID: "my", Kind: "image-source", Query: "child"})
		if err != nil || len(page.Entries) != 1 {
			t.Fatal(page, err)
		}
		child = page.Entries[0]
	}
	if _, err := r.FixtureProvider().Build(ctx, child.Ref, "child", "reviewed", "", false, nil); err != nil {
		t.Fatal(err)
	}
	changed := false
	_, err = r.FixtureProvider().Build(ctx, child.Ref, "child", "race", "", true, func(p core.ImageProgress) {
		switch p.Stage {
		case "Building parent image":
			put("images/base/prompt.md", "Racing change")
			changed = true
		case "Publishing image":
			// A check that only re-reads the source at publication would miss the change.
			put("images/base/prompt.md", "New")
		}
	})
	if err == nil || !changed {
		t.Fatal("built a changed sibling prompt")
	}
	if _, err := r.Images.Inspect("child:race"); err == nil {
		t.Fatal("published changed sibling prompt")
	}
}
