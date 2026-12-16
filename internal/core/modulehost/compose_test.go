package modulehost

import (
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestSupervisedComposeOperatorDeadlines(t *testing.T) {
	t.Parallel()
	m, err := ComposeManifest("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if m.State.OperatorDeadlines != nil || len(m.API.Commands) != 7 || len(m.API.RawRoutes) != 2 ||
		len(m.API.AgentRoutes) != 0 || len(m.AgentBins) != 0 || len(m.Capabilities) != 0 {
		t.Fatal("unexpected Compose declaration")
	}
	var groups []string
	for _, group := range m.API.Groups {
		groups = append(groups, group.Path)
	}
	if !slices.Equal(groups, []string{"team", "team.import", "team.import.archive", "onboarding"}) {
		t.Fatalf("groups = %v", groups)
	}
	want := map[string]modproto.OperatorDeadline{}
	for _, cmd := range m.API.Commands {
		if strings.HasPrefix(cmd.Path, "team.") {
			want[cmd.HTTP.Method+" "+cmd.HTTP.Path] = modproto.DeadlineCaller
		}
	}
	for _, rt := range m.API.RawRoutes {
		want[rt.Method+" "+rt.Path] = modproto.DeadlineCaller
	}
	p := supervisedModule{source: BundledModule{Manifest: m}, provider: bundled.Compose()}
	for range 2 {
		got := p.manifest().State.OperatorDeadlines
		if !maps.Equal(got, want) {
			t.Fatalf("deadlines = %v, want %v", got, want)
		}
		clear(got)
	}
}

func TestSupervisedComposeSibling(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "tariboy-module-compose")
	build := exec.Command("go", "build", "-o", path, "../../../cmd/tariboy-module-compose")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Compose: %v\n%s", err, out)
	}
	for _, arg := range []string{"version", "--version"} {
		cmd := exec.Command(path, arg)
		cmd.Dir, cmd.Env = dir, []string{}
		if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != version.Version {
			t.Fatalf("%s: %s, %v", arg, out, err)
		}
	}

	m, err := ComposeManifest(version.Version)
	if err != nil {
		t.Fatal(err)
	}
	src := BundledModule{Manifest: m, Executable: path}
	core := filepath.Join(dir, "core.sock")
	h := moduleHost(t, nil)
	if _, err := h.prepareProvider(t.Context(), src, core, bundled.Compose()); err != nil {
		t.Fatal(err)
	}
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := waitSupervised(t, h, "compose")
	if !slices.Equal(id.Permissions, []string{"agents.read", "compose.callbacks"}) {
		t.Fatalf("grants = %v", id.Permissions)
	}
	if _, err := h.Disable("compose"); err != nil {
		t.Fatal(err)
	}
	if err := h.processExited("compose"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-id.Lifetime():
	default:
		t.Fatal("Compose token still live")
	}
	if _, ok := h.RunningSocket("compose"); ok {
		t.Fatal("disabled Compose still available")
	}
}

func TestPrepareComposeMissingSibling(t *testing.T) {
	t.Parallel()
	m, err := ComposeManifest(version.Version)
	if err != nil {
		t.Fatal(err)
	}
	h := moduleHost(t, nil)
	dir := t.TempDir()
	src := BundledModule{Manifest: m, Executable: filepath.Join(dir, m.Exec)}
	if _, err := h.prepareProvider(t.Context(), src, filepath.Join(dir, "core.sock"), bundled.Compose()); err != nil {
		t.Fatal(err)
	}
	if h.serving[m.Name] != nil || h.Restart(m.Name) != ErrNotFound {
		t.Fatal("announced missing Compose sibling")
	}
}
