package agentdir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
)

func buildImage(t *testing.T, st *image.Store, name string) {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("BE A TEST AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, skill := range []string{"loop", "tasks"} {
		dir := filepath.Join(src, "skills", skill)
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+skill+"\ndescription: Test skill.\n---\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", skill+".sh"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := image.BuildV2(&imagefile.V2{
		SchemaVersion: 2, Dir: src,
		Prompts: []imagefile.PromptEntry{{File: "./task.md"}},
		Skills:  []imagefile.SkillEntry{{Dir: "./skills/loop"}, {Dir: "./skills/tasks"}},
	}, imagefile.ResolveRoots{}, image.Ref{Name: name, Tag: "latest"}, st, time.Now, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProvisionAndLayout(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	imgStore := &image.Store{Dir: filepath.Join(base, "images")}
	buildImage(t, imgStore, "basic")

	l := New(filepath.Join(base, "agents"), "smoke")
	a := agent.Agent{Name: "smoke", ImageRef: "basic:latest", Cwd: "", Capabilities: []string{"whoami", "loop", "messages", "context"}}
	if err := Provision(l, a, imgStore, image.Ref{Name: "basic", Tag: "latest"}); err != nil {
		t.Fatal(err)
	}
	// image unpacked
	if _, err := os.Stat(filepath.Join(l.ImageDir(), "prompt", "template.json")); err != nil {
		t.Fatalf("image not unpacked: %v", err)
	}
	// config.json is dead (never read at runtime) — Provision must NOT write it
	if _, err := os.Stat(filepath.Join(l.Root, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("config.json should not exist after Provision, stat err=%v", err)
	}
	// bin shims exist and are executable and reference the owning skill script.
	done, err := os.ReadFile(filepath.Join(l.BinDir(), "i-am-done"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(done), filepath.Join(l.ImageDir(), "skills/loop/scripts/loop.sh")) {
		t.Fatalf("i-am-done shim does not exec the loop skill script: %s", done)
	}
	if _, err := os.Stat(filepath.Join(l.BinDir(), "tools")); !os.IsNotExist(err) {
		t.Fatalf("central tools shim exists: %v", err)
	}
	info, _ := os.Stat(filepath.Join(l.BinDir(), "i-am-done"))
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("i-am-done not executable: %v", info.Mode())
	}
	// workdir default is the agent workdir
	if _, err := os.Stat(l.Workdir()); err != nil {
		t.Fatalf("workdir missing: %v", err)
	}
}

func TestLayoutPathsAndLive(t *testing.T) {
	t.Parallel()
	agents := t.TempDir()
	l := New(agents, "smoke")
	id := "smoke-20260706100000-1"
	if err := l.EnsureIteration(id); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(l.PromptPath(id)) != "PROMPT.md" {
		t.Fatalf("prompt path: %s", l.PromptPath(id))
	}
	if _, err := os.Stat(l.LogsDir(id)); err != nil {
		t.Fatalf("logs dir not created: %v", err)
	}
	// no shim.sock yet -> not live
	live, err := ListLive(agents, "")
	if err != nil || len(live) != 0 {
		t.Fatalf("unexpected live: %+v err=%v", live, err)
	}
	// drop the per-agent shim.sock placeholder -> becomes live, mapped to the
	// newest iteration.
	if err := os.WriteFile(l.ShimSock(), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	live, err = ListLive(agents, "")
	if err != nil || len(live) != 1 || live[0].Agent != "smoke" || live[0].ID != id {
		t.Fatalf("live = %+v err=%v", live, err)
	}
	if live[0].ShimSock != l.ShimSock() {
		t.Fatalf("live sock = %q, want %q", live[0].ShimSock, l.ShimSock())
	}
}

func TestListLiveMapsNewestIteration(t *testing.T) {
	t.Parallel()
	agents := t.TempDir()
	l := New(agents, "smoke")
	older := "smoke-20260706100000-1"
	newer := "smoke-20260706110000-1"
	for _, id := range []string{older, newer} {
		if err := l.EnsureIteration(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(l.ShimSock(), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := ListLive(agents, "")
	if err != nil || len(live) != 1 {
		t.Fatalf("live = %+v err=%v", live, err)
	}
	if live[0].ID != newer {
		t.Fatalf("mapped to %q, want newest %q", live[0].ID, newer)
	}
}

func TestLayoutAuditLog(t *testing.T) {
	t.Parallel()
	l := New("/agents", "manager")
	if got := l.AuditLog(); got != "/agents/manager/audit.jsonl" {
		t.Fatalf("AuditLog = %q", got)
	}
}

func TestProvisionReconcilesConditionalTasksShim(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	imgStore := &image.Store{Dir: filepath.Join(base, "images")}
	buildImage(t, imgStore, "basic")
	layout := New(filepath.Join(base, "agents"), "worker")
	ref := image.Ref{Name: "basic", Tag: "latest"}

	enabled := agent.Agent{
		Name: "worker", ImageRef: ref.String(),
		Capabilities: []string{"whoami", "loop", "messages", "tasks"},
	}
	if err := Provision(layout, enabled, imgStore, ref); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(layout.BinDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), filepath.Join(layout.ImageDir(), "skills/tasks/scripts/tasks.sh")) ||
		!strings.Contains(string(raw), `"$@"`) {
		t.Fatalf("tasks shim = %q", raw)
	}
	info, err := os.Stat(filepath.Join(layout.BinDir(), "tasks"))
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("tasks shim is not executable: info=%v err=%v", info, err)
	}

	disabled := enabled
	disabled.Capabilities = []string{"whoami", "loop", "messages"}
	if err := Provision(layout, disabled, imgStore, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(layout.BinDir(), "tasks")); !os.IsNotExist(err) {
		t.Fatalf("stale tasks shim survived disabled reprovision: %v", err)
	}
}
