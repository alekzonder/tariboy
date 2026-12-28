package paths

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEnsureFormatConcurrentFirstUse(t *testing.T) {
	for _, base := range []string{t.TempDir(), filepath.Join(t.TempDir(), "new")} {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 24 {
			wg.Go(func() {
				<-start
				if err := EnsureFormat(base); err != nil {
					t.Error(err)
					return
				}
				if data, err := os.ReadFile(filepath.Join(base, "VERSION")); err != nil || string(data) != "2\n" {
					t.Errorf("VERSION = %q, %v", data, err)
				}
			})
		}
		close(start)
		wg.Wait()
		entries, err := os.ReadDir(base)
		if err != nil || len(entries) != 1 || entries[0].Name() != "VERSION" || !entries[0].Type().IsRegular() {
			t.Fatalf("entries = %v, %v", entries, err)
		}
		before, err := entries[0].Info()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(base, "images"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := EnsureFormat(base); err != nil {
			t.Fatal(err)
		}
		if after, err := os.Stat(filepath.Join(base, "VERSION")); err != nil || !os.SameFile(before, after) {
			t.Fatalf("marker replaced on reopen: %v", err)
		}
	}
}

func TestEnsureFormatRefusesWithoutChanges(t *testing.T) {
	for _, tc := range []struct {
		name, file, data, link string
		want                   []string
	}{
		{"legacy", "core.db", "keep", "", []string{"missing", "stop", "back up", "manually", "local images", "mail", "agents", "modules"}},
		{"config only", "config.yaml", "keep", "", []string{"missing"}},
		{"empty", "VERSION", "", "", []string{"invalid"}},
		{"no newline", "VERSION", "1", "", []string{"invalid"}},
		{"leading zero", "VERSION", "01\n", "", []string{"invalid"}},
		{"trailing data", "VERSION", "1\n2\n", "", []string{"invalid"}},
		{"older", "VERSION", "0\n", "", []string{"format 0", "compatible"}},
		{"newer", "VERSION", "3\n", "", []string{"format 3", "compatible"}},
		{"marker link", "target", "2\n", "VERSION", []string{"symlink"}},
		{"images link", "VERSION", "2\n", "images", []string{"images", "symlink"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			file := filepath.Join(base, tc.file)
			if err := os.WriteFile(file, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			count := 1
			target := file
			if tc.link != "" {
				if tc.link == "images" {
					target = t.TempDir()
				}
				if err := os.Symlink(target, filepath.Join(base, tc.link)); err != nil {
					t.Fatal(err)
				}
				count++
			}
			err := EnsureFormat(base)
			if err == nil {
				t.Fatal("accepted incompatible root")
			}
			for _, part := range append(tc.want, base, "requires format 2") {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%v lacks %q", err, part)
				}
			}
			if entries, err := os.ReadDir(base); err != nil || len(entries) != count {
				t.Fatalf("entries changed: %v, %v", entries, err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != tc.data {
				t.Fatalf("file changed: %q, %v", got, err)
			}
			if tc.link != "" {
				if got, err := os.Readlink(filepath.Join(base, tc.link)); err != nil || got != target {
					t.Fatalf("link changed: %q, %v", got, err)
				}
			}
		})
	}
}
