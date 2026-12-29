package library

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
)

// OpenCode discovers nested Claude skills even when Claude's own sync is
// unavailable in a restricted session. Never combine multiple account caches.
func claudeSync(dir string) (source, bool) {
	base := filepath.Join(dir, "synced")
	if real, err := filepath.EvalSymlinks(base); err != nil || real != base {
		return source{}, false
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return source{}, false
	}
	var bucket string
	for _, entry := range entries {
		name, ok := strings.CutPrefix(entry.Name(), ".bucket-")
		if !ok {
			continue
		}
		if bucket != "" || name == "" || strings.HasPrefix(name, ".") || !entry.Type().IsRegular() {
			return source{}, false
		}
		bucket = filepath.Join(base, name)
	}
	if bucket == "" {
		return source{}, false
	}
	if info, err := os.Lstat(bucket); err != nil || !info.IsDir() {
		return source{}, false
	}
	raw, err := fsafe.ReadFileNoFollow(filepath.Join(bucket, "manifest.json"), 1<<20)
	var manifest struct{ Skills []struct{ Name string } }
	if err != nil || json.Unmarshal(raw, &manifest) != nil || len(manifest.Skills) == 0 {
		return source{}, false
	}
	names := make(map[string]bool, len(manifest.Skills))
	for _, skill := range manifest.Skills {
		names[skill.Name] = true
	}
	return source{
		LibrarySource: LibrarySource{ID: fmt.Sprintf("home:opencode:%x", sha256.Sum256([]byte(bucket))), Name: "Claude.ai Sync", Kind: "home", Harness: "opencode"},
		store:         stores.Store{Kind: stores.KindDir, Source: bucket}, native: []string{bucket}, synced: names,
	}, true
}
