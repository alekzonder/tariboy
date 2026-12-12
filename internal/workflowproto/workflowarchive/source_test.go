package workflowarchive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func put(t *testing.T, dir, name, content string, mode fs.FileMode) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestCheckScannedFiles(t *testing.T) {
	t.Parallel()
	src := &workflowfile.File{Statuses: []workflowfile.Status{
		{ID: "work", Owner: workflowfile.Owner{Kind: workflowfile.OwnerPool, Pool: "devs"}, Instructions: "./statuses/work.md",
			Transitions: []workflowfile.Transition{{On: "done", To: "watch", Checks: []workflowfile.Check{{Script: "./scripts/check.sh"}}}}},
		{ID: "watch", Owner: workflowfile.Owner{Kind: workflowfile.OwnerScript},
			Watch:       &workflowfile.Watch{Script: "./scripts/watch.sh", Every: "1m"},
			Transitions: []workflowfile.Transition{{On: "done", To: "finished"}}},
		{ID: "finished", Terminal: true},
	}}
	full := func() []FileEntry {
		return []FileEntry{
			{Path: "Workflowfile.yaml"},
			{Path: "scripts/check.sh", Executable: true},
			{Path: "scripts/watch.sh", Executable: true},
			{Path: "statuses/work.md"},
		}
	}
	if err := checkScanned(src, full()); err != nil {
		t.Fatalf("complete entries: %v", err)
	}
	cases := map[string]struct {
		mutate func([]FileEntry) []FileEntry
		path   string
	}{
		"missing instructions": {func(e []FileEntry) []FileEntry { return e[:3] }, "statuses/work.md"},
		"missing check script": {func(e []FileEntry) []FileEntry { return append(e[:1], e[2:]...) }, "scripts/check.sh"},
		"check not executable": {func(e []FileEntry) []FileEntry { e[1].Executable = false; return e }, "scripts/check.sh"},
		"watch not executable": {func(e []FileEntry) []FileEntry { e[2].Executable = false; return e }, "scripts/watch.sh"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := checkScanned(src, tc.mutate(full()))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("err = %v, want ErrInvalid naming %s", err, tc.path)
			}
		})
	}
}

func TestReadRegularRefusesSymlinkAndOversize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "real.txt", "secret", 0o644)
	if err := os.Symlink("real.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRegular(filepath.Join(dir, "link.txt"), 100); err == nil {
		t.Fatal("symlink was read")
	}
	put(t, dir, "big.txt", strings.Repeat("a", 50), 0o755)
	if _, _, err := readRegular(filepath.Join(dir, "big.txt"), 10); err == nil {
		t.Fatal("oversized file was read")
	}
	b, mode, err := readRegular(filepath.Join(dir, "big.txt"), 50)
	if err != nil || len(b) != 50 || mode.Perm()&0o111 == 0 {
		t.Fatalf("readRegular = %d bytes, %v, %v", len(b), mode, err)
	}
}

func TestStoreNameErrorsNameTheManifestField(t *testing.T) {
	t.Parallel()
	got := storeNameErrors(&workflowfile.File{Name: "a/b", WorkflowVersion: ".."})
	if len(got) != 2 || got[0].Code != "name_invalid" || got[0].Path != "name" ||
		got[1].Code != "version_invalid" || got[1].Path != "workflow_version" {
		t.Fatalf("errors = %#v", got)
	}
	if errs := storeNameErrors(&workflowfile.File{Name: "demo", WorkflowVersion: "1.0.0"}); len(errs) != 0 {
		t.Fatalf("valid names: %#v", errs)
	}
}

// TestScanCountsBytesReadAgainstTotal proves the total size limit counts the
// bytes actually read, not the sizes the walk saw: here every small file
// "grows" to the per-file limit between the walk and the read.
func TestScanCountsBytesReadAgainstTotal(t *testing.T) {
	// Sequential because this test replaces readSourceFile.
	dir := t.TempDir()
	n := int(maxTotalSize/maxFileSize) + 1
	for i := 0; i < n; i++ {
		put(t, dir, fmt.Sprintf("f%02d.txt", i), "x", 0o644)
	}
	grown := make([]byte, maxFileSize)
	readSourceFile = func(string, int64) ([]byte, fs.FileMode, error) { return grown, 0o644, nil }
	t.Cleanup(func() { readSourceFile = readRegular })
	_, err := scan(dir)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), fmt.Sprintf("source is larger than %d bytes", maxTotalSize)) {
		t.Fatalf("scan error = %v, want the total size limit", err)
	}
}
