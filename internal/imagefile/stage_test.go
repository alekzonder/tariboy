package imagefile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageRejectsSymlinkParentOfExternalSkill(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "images", "demo")
	other := t.TempDir()
	for _, p := range []string{dir, filepath.Join(other, "demo")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(root, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DefaultFilename), []byte("schema_version: 2\nskills: [{dir: ../../skills/demo}]\nprompts: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stageLayer(root, dir, filepath.Join(t.TempDir(), "images", "demo")); err == nil {
		t.Fatal("copied external skill through a symlink")
	}
}

func TestLayerRejectsNestedBuildRoot(t *testing.T) {
	dir := t.TempDir()
	if err := copyLayer(dir, filepath.Join(dir, "stage"), nil); err == nil || !strings.Contains(err.Error(), "inside source") {
		t.Fatalf("nested build: %v", err)
	}
}
