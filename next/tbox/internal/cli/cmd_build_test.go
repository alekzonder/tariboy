package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/source"
)

func runIn(t *testing.T, home, cwd string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := Env{
		Args:   args,
		Getenv: func(k string) string { return map[string]string{"TBOX_HOME": home}[k] },
		Stdout: &out,
		Stderr: &errb,
		Cwd:    cwd,
		Now:    func() time.Time { return time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC) },
	}
	code := Main(env)
	return code, out.String(), errb.String()
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func demoSource(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	writeFile(t, filepath.Join(dir, "Tariboyfile.yaml"), "schema_version: 3\nimage_version: 1.0.0\nskills:\n  - dir: ./skills/hello\nprompts:\n  - file: ./p.md\n")
	writeFile(t, filepath.Join(dir, "skills/hello/SKILL.md"), "---\nname: hello\ndescription: Says hello\n---\nbody\n")
	writeFile(t, filepath.Join(dir, "p.md"), "prompt\n")
	old := time.Now().Add(-time.Hour)
	_ = filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, old, old) })
	return dir
}

func TestBuildImagesShowRm(t *testing.T) {
	home, src := t.TempDir(), demoSource(t)

	code, out, errs := runIn(t, home, "/", "build", "--path", src)
	if code != 0 || !strings.Contains(errs, "Publishing image") {
		t.Fatalf("code %d %q", code, errs)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "built demo:1.0.0 ") || !strings.HasPrefix(lines[1], "built demo:latest ") {
		t.Fatalf("build output %q", out)
	}
	digest := strings.Fields(lines[0])[2]

	code, out, _ = runIn(t, home, src, "build")
	if code != 0 || out != "up to date demo "+digest+"\n" {
		t.Fatalf("second build %d %q", code, out)
	}

	writeFile(t, filepath.Join(src, "skills/hello/SKILL.md"), "---\nname: hello\ndescription: Says hello\n---\nchanged\n")
	code, out, _ = runIn(t, home, "/", "build", "--path", src)
	if code != 0 || !strings.Contains(out, "moved latest to new content\n") || !strings.Contains(out, "moved 1.0.0 to new content\n") {
		t.Fatalf("rebuild %d %q", code, out)
	}

	code, out, _ = runIn(t, home, "/", "images")
	if code != 0 || !strings.Contains(out, "NAME") || !strings.Contains(out, "demo") || !strings.Contains(out, "1.0.0") {
		t.Fatalf("images %d %q", code, out)
	}

	code, out, _ = runIn(t, home, "/", "image", "show", "demo")
	if code != 0 || !strings.Contains(out, "hello: Says hello") || !strings.Contains(out, "./p.md") {
		t.Fatalf("show %d %q", code, out)
	}

	for _, ref := range []string{"demo", "demo:1.0.0"} {
		if code, _, errs = runIn(t, home, "/", "image", "rm", ref); code != 0 {
			t.Fatalf("rm %s: %d %q", ref, code, errs)
		}
	}
	// The older archive is still in refs/ but untagged, so it does not list.
	code, out, _ = runIn(t, home, "/", "images")
	if code != 0 || strings.Contains(out, "demo") {
		t.Fatalf("images after rm %d %q", code, out)
	}
	if code, _, errs = runIn(t, home, "/", "image", "rm", "demo"); code != 1 || !strings.Contains(errs, "not found") {
		t.Fatalf("second rm %d %q", code, errs)
	}
}

func TestBuildErrors(t *testing.T) {
	home := t.TempDir()
	if code, _, _ := runIn(t, home, "/", "build", "--path", "/nonexistent-tbox-dir"); code != 1 {
		t.Fatalf("missing dir code %d", code)
	}
	if code, _, _ := runIn(t, home, "/", "build", "--bogus"); code != 2 {
		t.Fatalf("bad flag code %d", code)
	}
	if code, _, errs := runIn(t, home, "/", "build", "--path", demoSource(t), "--name", "My Image"); code != 1 || !strings.Contains(errs, "invalid image name") {
		t.Fatalf("bad name %d %q", code, errs)
	}
}

func TestBuildUpdatePrintsUpdatedLine(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	gitRun := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	repo := filepath.Join(t.TempDir(), "origin")
	writeFile(t, filepath.Join(repo, "skills/gamma/SKILL.md"), "---\nname: gamma\ndescription: Gamma\n---\none\n")
	gitRun(repo, "init", "-q", "-b", "main")
	gitRun(repo, "add", ".")
	gitRun(repo, "commit", "-q", "-m", "first")

	prev := newResolver
	newResolver = func(home paths.Home) *source.Resolver {
		return &source.Resolver{Home: home, Git: gitx.Git{AllowLocal: true}}
	}
	t.Cleanup(func() { newResolver = prev })

	dir := filepath.Join(t.TempDir(), "remote-demo")
	writeFile(t, filepath.Join(dir, "Tariboyfile.yaml"), "schema_version: 3\nimage_version: 1.0.0\nskills:\n  - git: "+repo+"\n    path: skills/gamma\n")
	home := t.TempDir()
	if code, _, errs := runIn(t, home, "/", "build", "--path", dir); code != 0 {
		t.Fatalf("first build %d %q", code, errs)
	}
	writeFile(t, filepath.Join(repo, "skills/gamma/SKILL.md"), "---\nname: gamma\ndescription: Gamma\n---\ntwo\n")
	gitRun(repo, "commit", "-q", "-am", "second")
	code, out, errs := runIn(t, home, "/", "build", "--path", dir, "--update")
	if code != 0 {
		t.Fatalf("update build %d %q", code, errs)
	}
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "updated ") {
			line = l
		}
	}
	f := strings.Fields(line)
	if len(f) != 3 || !strings.Contains(f[1], repo) || !regexp.MustCompile(`^[0-9a-f]{7}\.\.[0-9a-f]{7}$`).MatchString(f[2]) {
		t.Fatalf("output %q", out)
	}
}

// capabilitySource is a schema v2 source that declares a capability.
func capabilitySource(t *testing.T) string {
	t.Helper()
	dir := demoSource(t)
	writeFile(t, filepath.Join(dir, "Tariboyfile.yaml"), "schema_version: 2\ncapabilities:\n  - name: mail\nskills:\n  - dir: ./skills/hello\n")
	return dir
}

const capabilityWarning = "warning: image declares capabilities; skills that need the tariboy daemon will not work here\n"

func TestBuildPrintsWarnings(t *testing.T) {
	home, src := t.TempDir(), capabilitySource(t)
	code, out, errs := runIn(t, home, "/", "build", "--path", src)
	if code != 0 || !strings.HasSuffix(errs, capabilityWarning) || strings.Contains(out, "warning") {
		t.Fatalf("code %d out %q errs %q", code, out, errs)
	}
}

func TestDefaultStoreProtectsVersionBeforeDaemonStart(t *testing.T) {
	t.Parallel()
	home, src := t.TempDir(), demoSource(t)
	var out bytes.Buffer
	env := Env{Getenv: func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}, Stdout: &out, Stderr: &out}
	if code := runBuild(&env, []string{"--path", src}); code != 0 {
		t.Fatal(out.String())
	}
	writeFile(t, filepath.Join(src, "p.md"), "changed")
	if code := runBuild(&env, []string{"--path", src}); code == 0 || !strings.Contains(out.String(), "image_version") {
		t.Fatalf("code %d: %s", code, out.String())
	}
}

func TestStorageFormatBeforeWrites(t *testing.T) {
	t.Parallel()
	home, src := t.TempDir(), demoSource(t)
	writeFile(t, filepath.Join(home, "config.yaml"), "")
	for _, args := range [][]string{{"build"}, {"image", "new", "extra"}, {"store", "list"}, {"clean"}} {
		if code, _, errs := runIn(t, home, src, args...); code != 1 || !strings.Contains(errs, "missing VERSION") {
			t.Errorf("%v: code %d, stderr %q", args, code, errs)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("changed incompatible home: %v %v", entries, err)
	}
}

func TestBuildDiagnosticProgress(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	for _, want := range []string{"image.manifest_not_found", "image.prompt_not_found", "Publishing image"} {
		code, _, stderr := runIn(t, home, dir, "build", "--name", "test")
		if !strings.Contains(stderr, want) || strings.Contains(stderr, "PRIVATE") || (code == 0) != (want == "Publishing image") {
			t.Fatalf("%d %s", code, stderr)
		}
		writeFile(t, filepath.Join(dir, "Tariboyfile.yaml"), "schema_version: 3\nprompts:\n - file: ./token=PRIVATE.md\n")
		if want == "image.prompt_not_found" {
			writeFile(t, filepath.Join(dir, "token=PRIVATE.md"), "PRIVATE")
		}
	}
}
