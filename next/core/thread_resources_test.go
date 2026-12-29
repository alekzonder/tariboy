package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func testResources(t *testing.T, r *core.Runtime) (core.ResourceRef, core.ResourceRef) {
	t.Helper()
	save := func(kind, name string, files ...core.ResourceFile) core.ResourceRef {
		e, err := r.FixtureProvider().Save(t.Context(), core.ResourceDraft{SourceID: "my", Kind: kind, Name: name, Files: files})
		if err != nil {
			t.Fatal(err)
		}
		return e.Ref
	}
	review := save("skill", "review", core.ResourceFile{Path: "SKILL.md", Content: "---\nname: review\ndescription: Check changes\n---\nPinned."})
	tools := save("mcp", "tools", core.ResourceFile{Path: "Tariboyfile.yaml", Content: "schema_version: 5\nmcp:\n  - name: tools\n    dir: ./bin\n    command: ./tool\n"}, core.ResourceFile{Path: "bin/tool", Content: "#!/bin/sh\nexit 1", Executable: true})
	return review, tools
}

func TestThreadResourcesIsolation(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, `if test -f "$TARIBOY_SKILLS_DIR/review/SKILL.md"; then cat "$TARIBOY_SKILLS_DIR/review/SKILL.md"; fi`)
	r := runtimeForIteration(t, o)
	ref, _ := testResources(t, r)
	change := &core.EnvironmentChange{Add: []core.ResourceRef{ref, ref}}
	cwd := t.TempDir()
	cfg := core.ThreadConfig{CWD: cwd, Harness: "stub", ExecutionMode: "exec", PermissionMode: "default"}
	a, err := r.Threads.CreateWithEnvironment(ctx, cfg, change)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(o.BaseDir, "thread-resources", a.ID)); !os.IsNotExist(err) {
		t.Fatal("unexpected persistent copies")
	}
	path := filepath.Join(o.BaseDir, "modules", "sample", "data", "library", ref.Path, "SKILL.md")
	if err := os.WriteFile(path, []byte("---\nname: review\ndescription: Check changes\n---\nUpdated."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)

	if _, err := r.Threads.Configure(ctx, b.ID, *change); err == nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		env, err := r.Threads.Environment(ctx, id)
		if raw, err := json.Marshal(env); err != nil || strings.Contains(string(raw), o.BaseDir) {
			t.Fatal("private location exposed", err)
		}
		if err != nil || (len(env.Added) == 1) != (id == a.ID) {
			t.Fatal(env, err)
		}
		if _, err := r.Threads.Start(ctx, id, "hello"); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { th, _ := r.Threads.Get(ctx, id); return th.RunID == "" })
		out, err := r.Threads.Logs(ctx, id, "stdout")
		if err != nil || strings.Contains(string(out), "Updated.") != (id == a.ID) {
			t.Fatal(string(out), err)
		}
	}
	updated, err := r.Threads.Environment(ctx, a.ID)
	if err != nil || len(updated.Added) != 1 || updated.Added[0].Ref == ref {
		t.Fatal(updated, err)
	}
	ref = updated.Added[0].Ref
	nested := filepath.Join(filepath.Dir(path), "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "SKILL.md"), []byte("nested"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.Start(ctx, a.ID, "never"); err == nil {
		t.Fatal("nested skill accepted")
	}
	if err := os.Remove(filepath.Join(nested, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.Start(ctx, a.ID, "never"); err == nil {
		t.Fatal("missing source was accepted")
	}
	env, err := r.Threads.Environment(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Threads.Configure(ctx, a.ID, core.EnvironmentChange{Revision: env.Revision, Remove: []core.ResourceRef{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.Configure(ctx, a.ID, *change); err == nil {
		t.Fatal("stale revision accepted")
	}
	if files, err := os.ReadDir(cwd); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestThreadResourcesAgent(t *testing.T) {
	for _, policy := range []string{"fresh", "persistent"} {
		t.Run(policy, func(t *testing.T) {
			ctx := t.Context()
			r := runtimeForIteration(t, iterationOptions(t, `test -f "$TARIBOY_SKILLS_DIR/test/SKILL.md" || exit 1
if test -f "$TARIBOY_SKILLS_DIR/review/SKILL.md"; then echo yes; fi`))
			img, err := r.Images.Build(project(t, "role"), "demo", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", SessionPolicy: policy}); err != nil {
				t.Fatal(err)
			}
			ref, _ := testResources(t, r)
			run := func(change *core.EnvironmentChange, want bool) string {
				it, err := r.Iterations.StartWithEnvironment(ctx, "bob", "hello", "", change)
				if err != nil {
					t.Fatal(err)
				}
				awaitIteration(t, func() bool { done, _ := r.Iterations.Get(ctx, it.ID); return done.Status != "running" })
				out, err := r.Iterations.Logs(ctx, it.ID, "stdout")
				if err != nil || (string(out) == "yes\n") != want {
					t.Fatal(string(out), err)
				}
				env, err := r.Threads.Environment(ctx, it.ThreadID)
				if err != nil || len(env.Included) != 1 || (len(env.Added) == 1) != want || env.Lifetime != policy {
					t.Fatal(env, err)
				}
				if _, err := r.Threads.Configure(ctx, it.ThreadID, core.EnvironmentChange{Revision: env.Revision, Remove: []core.ResourceRef{env.Included[0].Ref}}); err == nil {
					t.Fatal("removed included skill")
				}
				return it.ThreadID
			}
			included := core.ResourceRef{SourceID: "images", Kind: "skill", Path: "skills/test", Revision: img.Digest}
			first := run(&core.EnvironmentChange{Add: []core.ResourceRef{ref}, Expected: []core.ResourceRef{included}}, true)
			second := run(nil, policy == "persistent")
			if (first == second) != (policy == "persistent") {
				t.Fatal(first, second)
			}
			if policy == "persistent" {
				env, err := r.Threads.Environment(ctx, second)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := r.Threads.Configure(ctx, second, core.EnvironmentChange{Revision: env.Revision, Remove: []core.ResourceRef{ref}}); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Iterations.StartWithEnvironment(ctx, "bob", "never", second, &core.EnvironmentChange{Expected: []core.ResourceRef{ref}}); err == nil || !strings.Contains(err.Error(), "no longer connected") {
					t.Fatal(err)
				}
				if err := r.Agents.ResetSession(ctx, "bob"); err != nil {
					t.Fatal(err)
				}
				run(nil, false)
			}
		})
	}
}

func TestMCPConsent(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	started := 0
	o.PrepareThreadMode = func(_ context.Context, _, _, _, _ string) (string, error) {
		started++
		return "", errors.New("unexpected launch")
	}
	r := runtimeForIteration(t, o)
	_, ref := testResources(t, r)
	th, err := r.Threads.Create(ctx, core.ThreadConfig{Harness: "opencode", CWD: t.TempDir(), PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	stale := ref
	stale.Revision = "other"
	for _, change := range []core.EnvironmentChange{
		{Add: []core.ResourceRef{ref}},
		{Add: []core.ResourceRef{ref}, ApprovedMCP: []core.ResourceRef{stale}},
		{Add: []core.ResourceRef{stale}, ApprovedMCP: []core.ResourceRef{stale}},
	} {
		_, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "never", Environment: &change})
		if err == nil || started != 0 {
			t.Fatal(err, started)
		}
	}
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Added) != 0 {
		t.Fatal(env, err)
	}
	if env, err = r.Threads.Configure(ctx, th.ID, core.EnvironmentChange{Revision: env.Revision, Add: []core.ResourceRef{ref}, ApprovedMCP: []core.ResourceRef{ref}}); err != nil || started != 0 {
		t.Fatal(err, started)
	}
	command := filepath.Join(o.BaseDir, "modules", "sample", "data", "library", ref.Path, "bin", "tool")
	if err := os.WriteFile(command, []byte("different executable"), 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(o.BaseDir, "mcp-snapshots", ref.Revision, "tools", "bin", "tool")
	if data, err := os.ReadFile(snapshot); err != nil || string(data) != "#!/bin/sh\nexit 1" {
		t.Fatal("source edit changed approved executable", err)
	}
	if err := r.Threads.Send(ctx, th.ID, "never"); err == nil || started != 0 {
		t.Fatal(err, started)
	}
}

func TestThreadResourcesDelivery(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	ref, mcp := testResources(t, r)
	cfg := core.ThreadConfig{Harness: "stub", ExecutionMode: "exec", CWD: t.TempDir(), PermissionMode: "default"}
	if _, err := r.Threads.CreateWithEnvironment(ctx, cfg, &core.EnvironmentChange{Add: []core.ResourceRef{mcp}, ApprovedMCP: []core.ResourceRef{mcp}}); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal(err)
	}
	cfg.Harness, cfg.ExecutionMode, cfg.Model, cfg.PermissionMode = "codex", "session", "review", "ask"
	a, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, a.ID)
	if err := r.Threads.Send(ctx, a.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	var current core.Thread
	awaitIteration(t, func() bool { current, _ = r.Threads.Get(ctx, a.ID); return len(current.Permissions) == 2 })
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: a.ID, Text: "never", Environment: &core.EnvironmentChange{Add: []core.ResourceRef{ref}}}); err == nil {
		t.Fatal("pending approval ignored")
	}
	if env, err := r.Threads.Environment(ctx, a.ID); err != nil || len(env.Added) != 0 {
		t.Fatal(env, err)
	}
	for i, decision := range []string{"allow", "deny"} {
		if err := r.Threads.Respond(ctx, a.ID, current.Permissions[i].PermissionID, decision); err != nil {
			t.Fatal(err)
		}
	}
	awaitIteration(t, func() bool { th, _ := r.Threads.Get(ctx, a.ID); return th.Status == "ready" })
}

func TestThreadResourcesSession(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	ref, mcp := testResources(t, r)
	cfg := core.ThreadConfig{Harness: "opencode", ExecutionMode: "session", CWD: t.TempDir(), PermissionMode: "default"}
	marker := filepath.Join(cfg.CWD, "mcp")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	th, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, th.ID)
	check := func(want bool) {
		paths, err := os.ReadFile(marker + "-skills")
		if err != nil || strings.Contains(string(paths), filepath.Join(o.BaseDir, "modules", "sample", "data", "library", ref.Path)) != want {
			t.Fatal(string(paths), err)
		}
		t.Helper()
		b, err := os.ReadFile(marker)
		if err != nil || strings.Contains(string(b), "tb_tools") != want || want && !strings.Contains(string(b), filepath.Join(o.BaseDir, "mcp-snapshots", mcp.Revision, "tools", "bin", "tool")) {
			t.Fatal(string(b), err)
		}
	}
	send := func(change *core.EnvironmentChange) string {
		t.Helper()
		_, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "prompt", Environment: change})
		if err != nil {
			t.Fatal(err)
		}
		var active core.Thread
		awaitIteration(t, func() bool { active, _ = r.Threads.Get(ctx, th.ID); return len(active.Permissions) > 0 })
		if err := r.Threads.CancelTurn(ctx, th.ID, active.RunID, active.RequestID); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { e, _ := r.Threads.Environment(ctx, th.ID); return e.CanReload })
		return active.RunID
	}
	first := send(&core.EnvironmentChange{Add: []core.ResourceRef{ref, mcp}, ApprovedMCP: []core.ResourceRef{mcp}})
	check(true)
	if err := r.Threads.Unload(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.History(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	check(false)
	second := send(nil)
	check(true)
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Added) != 2 || !env.CanReload {
		t.Fatal(env, err)
	}
	guard := &core.EnvironmentChange{Expected: []core.ResourceRef{ref, mcp}}
	if same := send(guard); same != second {
		t.Fatal("guard reloaded session")
	}
	if err := os.Remove(filepath.Join(o.BaseDir, "modules", "sample", "data", "library", ref.Path, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "never", Environment: guard}); err == nil {
		t.Fatal("missing live skill accepted")
	}
	third := send(&core.EnvironmentChange{Revision: env.Revision, Remove: []core.ResourceRef{ref, mcp}})
	if first == second || second == third {
		t.Fatal("did not reload")
	}
	check(false)
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "never", Environment: guard}); err == nil || !strings.Contains(err.Error(), "no longer connected") {
		t.Fatal(err)
	}
	if err := r.Threads.Remove(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(o.BaseDir, "thread-resources", th.ID)); !os.IsNotExist(err) {
		t.Fatal("pins left after removal", err)
	}
}

func TestThreadResourcesResume(t *testing.T) {
	for _, name := range []string{"opencode", "codex"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			o := iterationOptions(t, "exit 1")
			bin, _ := filepath.Abs("internal/testdata")
			o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
			r := runtimeForIteration(t, o)
			ref, _ := testResources(t, r)
			cfg := core.ThreadConfig{Harness: name, CWD: t.TempDir(), PermissionMode: "default"}
			if err := os.WriteFile(filepath.Join(cfg.CWD, "volatile"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			th, err := r.Threads.Create(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Threads.Remove(ctx, th.ID)
			if err := r.Threads.Send(ctx, th.ID, "prompt"); err != nil {
				t.Fatal(err)
			}
			if name == "opencode" {
				awaitIteration(t, func() bool { th, _ = r.Threads.Get(ctx, th.ID); return len(th.Permissions) > 0 })
				if err := r.Threads.Cancel(ctx, th.ID); err != nil {
					t.Fatal(err)
				}
			}
			awaitIteration(t, func() bool { th, _ = r.Threads.Get(ctx, th.ID); return th.Status == "ready" })
			_, err = r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "must not be delivered", Environment: &core.EnvironmentChange{Add: []core.ResourceRef{ref}}})
			if !errors.Is(err, harnesskit.ErrUnsupported) {
				t.Fatal(err)
			}
			env, err := r.Threads.Environment(ctx, th.ID)
			if err != nil || len(env.Added) != 0 {
				t.Fatal(env, err)
			}
			if name == "opencode" && env.State != "resume_required" {
				t.Fatal(env)
			}
		})
	}
}

func TestThreadResourcesAgentMCPConsent(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	_, ref := testResources(t, r)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	marker := filepath.Join(cwd, "mcp")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte("refusal"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", CWD: cwd, ExecutionMode: "session", PermissionMode: "default", SessionPolicy: "persistent", IntervalSeconds: 3600}); err != nil {
		t.Fatal(err)
	}
	pending := core.EnvironmentChange{Add: []core.ResourceRef{ref}}
	if _, err := r.Iterations.StartWithEnvironment(ctx, "bob", "never", "", &pending); err == nil {
		t.Fatal("no approval")
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	wait := func(n int, connected bool) string {
		t.Helper()
		var rows []core.Iteration
		awaitIteration(t, func() bool {
			rows, _ = r.Iterations.List(ctx, "bob")
			return len(rows) == n && rows[0].Status != "running"
		})
		b, err := os.ReadFile(marker)
		if err != nil || rows[0].Delivery != "accepted" || strings.Contains(string(b), "tb_tools") != connected {
			t.Fatal(rows, string(b), err)
		}
		return rows[0].ThreadID
	}
	id := wait(1, false)
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	pending.ApprovedMCP = []core.ResourceRef{ref}
	if _, err := r.Iterations.StartWithEnvironment(ctx, "bob", "manual", id, &pending); err != nil {
		t.Fatal(err)
	}
	wait(2, true)
	if _, err := r.Iterations.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	wait(3, true)
}

func TestThreadResourcesNative(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	cwd := t.TempDir()
	for _, root := range []string{cwd, o.RuntimeDir} {
		path := filepath.Join(root, ".agents", "skills", "review")
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("---\nname: review\ndescription: Already installed\n---\n"), 0400); err != nil {
			t.Fatal(err)
		}
	}
	r := runtimeForIteration(t, o)
	ref, _ := testResources(t, r)
	th, err := r.Threads.Create(ctx, core.ThreadConfig{Harness: "codex", CWD: cwd, PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Native) != 2 || env.Native[0].Ref == env.Native[1].Ref {
		t.Fatal(env, err)
	}
	if _, err := r.Threads.Configure(ctx, th.ID, core.EnvironmentChange{Add: []core.ResourceRef{ref}}); err == nil {
		t.Fatal("shadowed native skill")
	}
}

func TestThreadResourcesClaude(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	o.Environment = append(o.Environment, "PATH="+o.RuntimeDir+":/bin:/usr/bin")
	script := `#!/usr/bin/env python3
import sys,json,os
if "--help" in sys.argv: print("--plugin-dir");sys.exit()
def arg(key): return sys.argv[sys.argv.index(key)+1]
if "--plugin-dir" in sys.argv:
 assert os.path.isfile(os.path.join(arg("--plugin-dir"),"skills","review","SKILL.md"))
 assert "--mcp-config" in sys.argv
 assert "tb_tools" in json.loads(arg("--mcp-config"))["mcpServers"]
 assert os.environ["HOME"]==os.path.dirname(sys.argv[0])
session=arg("--resume") if "--resume" in sys.argv else arg("--session-id")
for line in sys.stdin:
 m=json.loads(line)
 if m["type"]=="control_request":
  print(json.dumps(dict(type="control_response",response=dict(request_id=m["request_id"],subtype="success",response=dict(claude_code_version="2.1.346",current_permission_mode="default")))),flush=True)
  if m["request"]["subtype"]=="interrupt":
   print(json.dumps(dict(type="result",session_id=session,subtype="error_during_execution",terminal_reason="aborted_streaming",is_error=True)),flush=True)
 if m["type"]=="user" and "--resume" in sys.argv:
  assert "--plugin-dir" in sys.argv
  print(json.dumps(dict(type="result",session_id=session,subtype="success",result="ok",is_error=False,stop_reason="end_turn")),flush=True)
`
	if err := os.WriteFile(filepath.Join(o.RuntimeDir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	r := runtimeForIteration(t, o)
	ref, mcp := testResources(t, r)
	cfg := core.ThreadConfig{CWD: t.TempDir(), Harness: "claude", PermissionMode: "default"}
	th, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, th.ID)
	if err := r.Threads.Send(ctx, th.ID, "active"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { cur, _ := r.Threads.Get(ctx, th.ID); return cur.RequestID != "" })
	draft := core.ThreadSend{ID: th.ID, Text: "manual", Environment: &core.EnvironmentChange{Add: []core.ResourceRef{ref, mcp}, ApprovedMCP: []core.ResourceRef{mcp}}}
	if _, err := r.Threads.SendRequest(ctx, draft); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	if e, err := r.Threads.Environment(ctx, th.ID); err != nil || len(e.Added) != 0 || e.State != "wait" {
		t.Fatal(e, err)
	}
	if err := r.Threads.Cancel(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	ready := func() bool { e, _ := r.Threads.Environment(ctx, th.ID); return e.CanReload }
	awaitIteration(t, ready)
	if _, err := r.Threads.SendRequest(ctx, draft); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, ready)
	if e, err := r.Threads.Environment(ctx, th.ID); err != nil || len(e.Added) != 2 {
		t.Fatal(e, err)
	}
	if files, err := os.ReadDir(cfg.CWD); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestThreadResourcesFailedShim(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 0")
	o.ShimBin = "/bin/false"
	r := runtimeForIteration(t, o)
	ref, _ := testResources(t, r)
	change := &core.EnvironmentChange{Add: []core.ResourceRef{ref}}
	th := newProcessThread(t, r, "exec")
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "never", Environment: change}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", SessionPolicy: "persistent"}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartWithEnvironment(ctx, "bob", "never", "", change)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{th.ID, it.ThreadID} {
		awaitIteration(t, func() bool { row, err := r.Threads.Get(ctx, id); return err == nil && row.RunID == "" })
		if env, err := r.Threads.Environment(ctx, id); err != nil || len(env.Added) > 0 || env.Revision != "" {
			t.Error("early shim exit published resources", env, err)
		}
	}
}

func TestThreadResourcesImageConflict(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin", "COMPLETE_TURN=1")
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	native := filepath.Join(cwd, ".agents", "skills", "test")
	if err := os.MkdirAll(native, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(native, "SKILL.md"), []byte("---\nname: test\ndescription: Already installed\n---\n"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", PermissionMode: "default", CWD: cwd}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Iterations.Start(ctx, "bob"); err == nil {
		t.Fatal("image shadowed a native skill")
	}
	if rows, err := r.Iterations.List(ctx, "bob"); err != nil || len(rows) > 0 {
		t.Fatal(rows, err)
	}
}

func TestThreadResourcesActiveSnapshot(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin := t.TempDir()
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nfor i in $(seq 1 200); do test -f done && exit 0; sleep 0.05; done\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r := runtimeForIteration(t, o)
	ref, _ := testResources(t, r)
	cwd := t.TempDir()
	dir := filepath.Join(cwd, ".agents", "skills", "original")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(path, []byte("---\nname: original\ndescription: Already installed\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	th, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: cwd, Harness: "codex", ExecutionMode: "exec", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "hello", Environment: &core.EnvironmentChange{Add: []core.ResourceRef{ref}}}); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { row, _ := r.Threads.Get(ctx, th.ID); return row.Status == "running" })
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Native) != 1 || len(env.Added) != 1 {
		t.Error("active snapshot changed", env, err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "done"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { row, _ := r.Threads.Get(ctx, th.ID); return row.RunID == "" })
	after, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(after.Added) != 1 || after.Revision != env.Revision {
		t.Fatal("lost selection", after, err)
	}
}

func TestThreadResourcesNativePartial(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	home, cwd := t.TempDir(), t.TempDir()
	o.Environment = []string{"HOME=" + home, "PATH=" + bin + ":/bin:/usr/bin"}
	r := runtimeForIteration(t, o)
	for name, body := range map[string]string{"valid": "---\nname: valid\ndescription: Check changes\n---\n", "broken": "invalid"} {
		dir := filepath.Join(home, ".codex", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	th, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: cwd, Harness: "codex", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, th.ID)
	env, err := r.Threads.Environment(ctx, th.ID)
	if err != nil || len(env.Native) != 1 || env.Native[0].Name != "valid" {
		t.Fatal(env, err)
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, ".codex/skills/valid/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "never", Environment: &core.EnvironmentChange{Expected: []core.ResourceRef{env.Native[0].Ref}}}); err == nil || !strings.Contains(err.Error(), "no longer connected") {
		t.Fatal(err)
	}
}

func TestThreadResourcesPrivateImage(t *testing.T) {
	ctx := t.Context()
	r := runtimeForIteration(t, iterationOptions(t, "exit 0"))
	dir := project(t, "role")
	if err := os.WriteFile(filepath.Join(dir, "skills/test/SKILL.md"), []byte("---\nname: test\ndescription: postgresql://user:private@example.com/db\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Images.Build(dir, "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartWithPrompt(ctx, "bob", "hello")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { done, _ := r.Iterations.Get(ctx, it.ID); return done.Status != "running" })
	env, err := r.Threads.Environment(ctx, it.ThreadID)
	if err != nil || len(env.Included) != 1 || strings.Contains(env.Included[0].Description, "private") {
		t.Fatal(env, err)
	}
}

func TestThreadResourcesSteer(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	r := runtimeForIteration(t, o)
	img, err := r.Images.Build(project(t, "role"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "mode"), []byte("steer"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "opencode", PermissionMode: "default", CWD: cwd, TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	var live core.Thread
	awaitIteration(t, func() bool { live, _ = r.Threads.Get(ctx, it.ThreadID); return live.RequestID != "" })
	ref := core.ResourceRef{SourceID: "images", Kind: "skill", Path: "skills/test", Revision: "stale"}
	msg := core.ThreadSend{ID: it.ThreadID, RunID: it.ID, RequestID: live.RequestID, Text: "steer", Environment: &core.EnvironmentChange{Expected: []core.ResourceRef{ref}}}
	if _, err := r.Threads.SendRequest(ctx, msg); err == nil || !strings.Contains(err.Error(), "no longer connected") {
		t.Fatal(err)
	}
	msg.Environment.Expected[0].Revision = img.Digest
	if _, err := r.Threads.SendRequest(ctx, msg); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { done, _ := r.Iterations.Get(ctx, it.ID); return done.Status == "completed" })
}

func TestThreadNativeMCPToggle(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	home, cwd := t.TempDir(), t.TempDir()
	o.Environment = []string{"HOME=" + home, "PATH=" + bin + ":/bin:/usr/bin"}
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".codex", "config.toml")
	const settings = "[mcp_servers.docs]\ncommand = \"echo\"\n"
	if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	r := runtimeForIteration(t, o)
	create := func() string {
		th, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: cwd, Harness: "codex", PermissionMode: "default"})
		if err != nil {
			t.Fatal(err)
		}
		return th.ID
	}
	check := func(id, status string) core.ThreadEnvironment {
		e, err := r.Threads.Environment(ctx, id)
		if err != nil || len(e.Native) != 1 || e.Native[0].Status != status || len(e.Added) != 0 {
			t.Fatal(e, err)
		}
		return e
	}
	a, b := create(), create()
	original := check(a, "native")
	ref := original.Native[0].Ref
	disable := core.EnvironmentChange{Revision: original.Revision, Remove: []core.ResourceRef{ref}}
	if _, err := r.Threads.Configure(ctx, a, disable); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	muted := check(a, "muted")
	check(b, "native")
	if _, err := r.Threads.Configure(ctx, a, disable); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: a, Text: "never", Environment: &core.EnvironmentChange{Expected: []core.ResourceRef{ref}}}); err == nil {
		t.Fatal("muted mention accepted")
	}
	if _, err := r.Threads.Configure(ctx, a, core.EnvironmentChange{Revision: muted.Revision, Add: []core.ResourceRef{ref}}); err != nil {
		t.Fatal(err)
	}
	check(a, "native")
	if data, err := os.ReadFile(path); err != nil || string(data) != settings {
		t.Fatal("profile changed")
	}
}
