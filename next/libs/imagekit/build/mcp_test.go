package build

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

const serverYAML = `mcp:
  - name: example
    dir: ./tool
    command: './bin/a "server"'
    args: ["--prefix", 'say "hi"', "", "$HOME"]
`
const command = `bin/a "server"`

func mcpSource(t *testing.T, body string) string {
	t.Helper()
	dir := source(t, "schema_version: 5\n"+body+serverYAML)
	file := filepath.Join(dir, "tool", command)
	write(t, file, "not executed")
	if err := os.Chmod(file, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMCPParentsAndRegistry(t *testing.T) {
	store := imgstore.Store{Dir: t.TempDir()}
	base := source(t, "schema_version: 4\ncapabilities: [{name: mail}]\n")
	parent := opts(base, store)
	parent.Tariboy, parent.Name = true, "parent"
	if _, err := Build(parent); err != nil {
		t.Fatal(err)
	}
	oldChild := opts(source(t, "schema_version: 4\nfrom: parent\n"), store)
	if _, err := Build(oldChild); err != nil {
		t.Fatal(err)
	}
	parent.SourceDir = mcpSource(t, "from: "+base+"\n")
	write(t, filepath.Join(parent.SourceDir, "tool/old"), "obsolete")
	first, err := Build(parent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(oldChild); err == nil {
		t.Fatal("cached v4 child accepted new MCP parent")
	}
	child := opts(mcpSource(t, "from: "+parent.SourceDir+"\n"), store)
	child.Tariboy = true
	local, err := Build(child)
	if err != nil || local.Digest == first.Digest {
		t.Fatal(local, err)
	}
	file := filepath.Join(child.SourceDir, tfile.Filename)
	write(t, file, "schema_version: 5\nfrom: parent\n"+serverYAML)
	tagged, err := Build(child)
	if err != nil || tagged.Digest != local.Digest {
		t.Fatal(tagged, err)
	}
	if _, err := os.Stat(filepath.Join(store.SnapshotDir(tagged.Digest), "mcp/example/old")); !os.IsNotExist(err) {
		t.Fatal("obsolete file inherited", err)
	}
	write(t, file, "schema_version: 5\nfrom: parent\n")
	if r, err := Build(child); err != nil || r.Digest != first.Digest {
		t.Fatal("parent changed", r, err)
	}
	for _, ref := range []string{"parent", parent.SourceDir} {
		write(t, file, "schema_version: 4\nfrom: "+ref+"\n")
		var diagnostic *diagnostickit.Diagnostic
		if _, err := Build(child); !errors.As(err, &diagnostic) || !strings.Contains(diagnostic.Hint, "5") {
			t.Errorf("v4 child: %v", err)
		}
	}
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	ref := strings.TrimPrefix(srv.URL, "http://") + "/team/mcp:v1"
	if _, err := store.Push(t.Context(), "sha256:"+tagged.Digest, ref); err != nil {
		t.Fatal(err)
	}
	fresh := imgstore.Store{Dir: t.TempDir()}
	img, err := fresh.Pull(t.Context(), ref)
	if err != nil || img.Manifest.Digest != tagged.Digest || len(img.Manifest.Capabilities) != 1 {
		t.Fatal(img.Manifest, err)
	}
	if len(img.Manifest.MCP) != 1 {
		t.Fatal("missing MCP declaration")
	}
	server := img.Manifest.MCP[0]
	if server.Name != "example" || server.ArchiveRoot != "mcp/example" || server.Command != command || !slices.Equal(server.Args, []string{"--prefix", `say "hi"`, "", "$HOME"}) {
		t.Fatal("changed MCP declaration")
	}
	path := filepath.Join(fresh.SnapshotDir(tagged.Digest), "mcp/example", command)
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0500 {
		t.Fatal(info, err)
	}
	if _, err := fresh.Pull(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if again, err := os.Stat(path); err != nil || !os.SameFile(info, again) {
		t.Fatal("healthy snapshot was replaced")
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.OpenReference(ref); err == nil {
		t.Fatal("accepted non-executable snapshot command")
	}
}

func TestMCPRelativeFingerprint(t *testing.T) {
	t.Chdir(mcpSource(t, ""))
	f, err := tfile.Parse(".")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Fingerprint(f); err != nil {
		t.Fatal(err)
	}
}

func TestMCPCache(t *testing.T) {
	dir := mcpSource(t, "prompts: [{file: ./prompt.md}]\n")
	o := opts(dir, imgstore.Store{Dir: t.TempDir()})
	file := filepath.Join(dir, tfile.Filename)
	helper := filepath.Join(dir, "tool/evals/data")
	write(t, helper, "first")
	build := func(wantBuilt bool) (string, string) {
		t.Helper()
		r, err := Build(o)
		if err != nil || r.Built != wantBuilt {
			t.Fatal(r, err)
		}
		b, err := os.ReadFile(filepath.Join(o.Store.Dir, "blobs/sha256", r.Digest))
		if err != nil {
			t.Fatal(err)
		}
		var m v1.Manifest
		if err := json.Unmarshal(b, &m); err != nil || len(m.Layers) != 2 {
			t.Fatal(m, err)
		}
		return r.Digest, m.Layers[0].Digest.Hex
	}
	digest, layer := build(true)
	build(false)
	o.NoCache = true
	if d, _ := build(true); d != digest {
		t.Fatal("no-cache changed digest")
	}
	o.NoCache = false
	write(t, filepath.Join(dir, "prompt.md"), "updated")
	promptDigest, promptLayer := build(true)
	if promptDigest == digest || promptLayer != layer {
		t.Fatal("prompt edit changed MCP layer")
	}
	write(t, file, "schema_version: 5\nprompts: [{file: ./prompt.md}]\n"+strings.Replace(serverYAML, "hi", "hello", 1))
	if d, l := build(true); d == promptDigest || l != layer {
		t.Fatal("args edit changed MCP layer")
	}
	write(t, helper, "other")
	_, changed := build(true)
	if changed == layer {
		t.Fatal("edit missed")
	}
	if err := os.Chmod(helper, 0700); err != nil {
		t.Fatal(err)
	}
	modeDigest, modeLayer := build(true)
	if modeLayer == changed {
		t.Fatal("mode change missed")
	}
	write(t, file, "schema_version: 5\nprompts: [{file: ./prompt.md}]\n"+strings.NewReplacer("hi", "hello", command, "evals/data").Replace(serverYAML))
	if d, l := build(true); d == modeDigest || l != modeLayer {
		t.Fatal("command edit missed or repacked the MCP layer")
	}
}

func TestMCPInvalid(t *testing.T) {
	dir := mcpSource(t, "")
	o := opts(dir, imgstore.Store{Dir: t.TempDir()})
	valid := "schema_version: 5\n" + serverYAML
	for _, body := range []string{
		"schema_version: 4\nmcp: []\n",
		"schema_version: 4\nmcp: null\n",
		"schema_version: 5\nmcp: null\n",
		valid + "  - {name: example, dir: ./tool, command: ./server}\n",
		valid + "    env: {}\n",
		valid + "    url: https://example.com\n",
		strings.Replace(valid, "example", "Bad", 1),
		strings.Replace(valid, "./tool", filepath.Join(dir, "tool"), 1),
		strings.Replace(valid, "./tool", "./unused/../tool", 1),
		strings.Replace(valid, "./bin", "./x/../bin", 1),
		strings.Replace(valid, "./bin", "/bin", 1),
		strings.Replace(valid, "./bin", "./missing", 1),
		strings.Replace(valid, `"$HOME"`, `"secret\0"`, 1),
		strings.Replace(valid, `"$HOME"`, "123", 1),
		strings.Replace(valid, `"$HOME"`, "null", 1),
		strings.Replace(valid, "$HOME", strings.Repeat("x", 32768), 1),
	} {
		write(t, filepath.Join(dir, tfile.Filename), body)
		if _, err := Build(o); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid input %.150s: %v", body, err)
		}
	}
	write(t, filepath.Join(dir, tfile.Filename), valid)
	target := filepath.Join(dir, "tool", command)
	other := filepath.Join(dir, "tool/other")
	for _, makeBad := range []func() error{
		func() error { return os.Symlink(target, other) },
		func() error { return os.Link(target, other) },
		func() error { return syscall.Mkfifo(other, 0600) },
	} {
		if err := makeBad(); err != nil {
			t.Fatal(err)
		}
		if _, err := Build(o); err == nil {
			t.Fatal("accepted unsafe MCP tree")
		}
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(dir, "tool/.wh..wh..opq")
	write(t, marker, "")
	if _, err := Build(o); err == nil {
		t.Fatal("accepted whiteout in source")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(o); err == nil {
		t.Fatal("accepted non-executable command")
	}
}

func TestMCPMarshal(t *testing.T) {
	dir := mcpSource(t, "")
	f, err := tfile.Parse(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := tfile.Marshal(f)
	if err != nil || !strings.Contains(string(b), "mcp:") {
		t.Fatal(string(b), err)
	}
	write(t, filepath.Join(dir, tfile.Filename), string(b))
	got, err := tfile.Parse(dir)
	if err != nil || len(got.MCP) != 1 || got.MCP[0].Command != f.MCP[0].Command || !slices.Equal(got.MCP[0].Args, f.MCP[0].Args) {
		t.Fatal("MCP round trip failed", err)
	}
}
