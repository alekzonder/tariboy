package archive

import (
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
)

func TestMCPIntegrity(t *testing.T) {
	img := sample(t)
	files := []skill.File{{RelativePath: "run", Executable: true, SHA256: sha256hex(nil)}}
	hash, err := skill.TreeHash(files)
	if err != nil {
		t.Fatal(err)
	}
	srv := MCPServer{Name: "example", Command: "run", ArchiveRoot: "mcp/example", TreeSHA256: hash}
	if err := img.AddMCP(Image{}, []MCPTree{{Server: srv, Files: files}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Validate(img.Members); err != nil {
		t.Fatal(err)
	}
	change := func(k string, v any) func(map[string]any) {
		return func(f map[string]any) { f["mcp"].([]any)[0].(map[string]any)[k] = v }
	}
	for name, edit := range map[string]func(map[string]any){
		"undeclared": func(f map[string]any) { delete(f, "mcp") },
		"duplicate":  func(f map[string]any) { f["mcp"] = []MCPServer{srv, srv} },
		"root":       change("archive_root", "skills/hello"),
		"escape":     change("command", "a/../run"),
		"missing":    change("command", "absent"),
		"hash":       change("tree_sha256", "broken"),
		"args":       change("args", []any{nil}),
		"NUL":        change("args", []string{"x\x00"}),
		"unknown":    change("env", map[string]string{}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Validate(editManifest(t, edit)(slices.Clone(img.Members))); err == nil {
				t.Fatal("accepted invalid MCP declaration")
			}
		})
	}
	img.Members[len(img.Members)-1].Body = []byte("tampered")
	if _, err := Validate(img.Members); err == nil {
		t.Fatal("accepted tampered MCP command")
	}
}
