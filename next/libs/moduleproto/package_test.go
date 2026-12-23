package moduleproto

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadPackageChecksDeclaredExecutables(t *testing.T) {
	dir := t.TempDir()
	manifest := strings.Replace(sample, `"permissions":`, `"programs":[{"name":"tcount","tools":["measure"]}],"permissions":`, 1)
	for file, body := range map[string]string{"module.json": manifest, "sample-bin": "server", "tcount": "client"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	m, err := ReadPackage(dir, nil)
	if err != nil || !slices.Equal(m.Executables(), []string{"sample-bin", "tcount"}) {
		t.Fatal(m, err)
	}
	if _, err := ReadPackage(dir, &Permissions{}); err == nil {
		t.Fatal("host ignored permission catalog")
	}
	client := filepath.Join(dir, "tcount")
	reject := func(reason string) {
		t.Helper()
		if _, err := ReadPackage(dir, nil); err == nil {
			t.Errorf("accepted %s", reason)
		}
	}
	if err := os.Chmod(client, 0600); err != nil {
		t.Fatal(err)
	}
	reject("non-executable client")
	if err := os.Rename(client, filepath.Join(dir, "unknown")); err != nil {
		t.Fatal(err)
	}
	reject("undeclared file replacing client")
	if err := os.Symlink("sample-bin", client); err != nil {
		t.Fatal(err)
	}
	reject("extra file")
	if err := os.Remove(filepath.Join(dir, "unknown")); err != nil {
		t.Fatal(err)
	}
	reject("symlinked client")
}

func TestLinkedProgramRequiresUnchangedPrivateCopy(t *testing.T) {
	home := t.TempDir()
	dir := ProgramDir(home, "sample")
	link := filepath.Join(home, ".local/bin/tcount")
	for _, p := range []string{dir, filepath.Dir(link)} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte("client")
	src := filepath.Join(home, "client")
	if err := os.WriteFile(src, body, 0700); err != nil {
		t.Fatal(err)
	}
	var copied bytes.Buffer
	digest, err := CopyExecutable(src, &copied)
	want := sha256.Sum256(body)
	if err != nil || !bytes.Equal(digest, want[:]) || !bytes.Equal(copied.Bytes(), body) {
		t.Fatal(digest, copied.String(), err)
	}
	target := filepath.Join(dir, fmt.Sprintf("tcount-%x", digest))
	if err := os.WriteFile(target, copied.Bytes(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if owner, got, err := LinkedProgram(home, link); err != nil || owner != "sample" || got != target {
		t.Fatal(owner, got, err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LinkedProgram(home, link); err == nil {
		t.Fatal("accepted public directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LinkedProgram(home, link); err == nil {
		t.Fatal("accepted modified copy")
	}
}
