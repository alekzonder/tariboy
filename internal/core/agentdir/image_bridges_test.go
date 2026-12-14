package agentdir

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentskills"
	"github.com/alekzonder/tariboy/internal/imagefile"
)

func TestSyncBridgeTreeIgnoresUnsupportedDirectorySyncOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := syncBridgeTreeWith(root, func(name string) error {
		if name == root {
			return os.ErrInvalid
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unsupported directory sync was fatal: %v", err)
	}

	err = syncBridgeTreeWith(root, func(name string) error {
		if name == file {
			return os.ErrInvalid
		}
		return nil
	})
	if !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("regular file sync error = %v, want os.ErrInvalid", err)
	}
}

func bridgeFixture(t *testing.T) (string, []agentskills.Metadata) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "review")
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: review\ndescription: Review code safely.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "check.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prepared, err := agentskills.Prepare(imagefile.ResolvedDirectory{Source: "./skills/review", Path: dir, Category: "source"})
	if err != nil {
		t.Fatal(err)
	}
	meta := prepared.Metadata
	return root, []agentskills.Metadata{{
		Name: meta.Name, Description: meta.Description, Source: meta.Source, Category: meta.Category,
		ArchiveRoot: meta.ArchiveRoot, FileCount: meta.FileCount, Size: meta.Size, TreeSHA256: meta.TreeSHA256,
	}}
}

func TestImageBridgeDirUsesDigestContractAndHarness(t *testing.T) {
	t.Parallel()
	l := New(t.TempDir(), "worker")
	digest := strings.Repeat("a", 64)
	got, err := l.ImageBridgeDir(digest, "1", "claude")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(l.Root, "image-bridges", digest, "1", "claude")
	if got != want || l.ImageBridgesDir() != filepath.Join(l.Root, "image-bridges") {
		t.Fatalf("bridge paths = %q / %q, want %q", got, l.ImageBridgesDir(), want)
	}
}

func TestImageBridgeDirRejectsUnsafeSegments(t *testing.T) {
	t.Parallel()
	l := New(t.TempDir(), "worker")
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct{ digest, contract, harness string }{
		{"", "1", "claude"}, {"sha256:" + digest, "1", "claude"}, {strings.Repeat("A", 64), "1", "claude"},
		{digest, "", "claude"}, {digest, "../1", "claude"}, {digest, "1", ""}, {digest, "1", "../claude"},
	} {
		if _, err := l.ImageBridgeDir(tc.digest, tc.contract, tc.harness); err == nil {
			t.Fatalf("accepted unsafe bridge key %#v", tc)
		}
	}
}

func TestPrepareImageBridgeCopiesSkillsAndGeneratedFilesOwnerOnly(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	expected[0].ClientVersion = "0.45.2"
	l := New(t.TempDir(), "worker")
	finalDir, err := l.ImageBridgeDir(strings.Repeat("b", 64), "1", "claude")
	if err != nil {
		t.Fatal(err)
	}
	plan := BridgePlan{
		SkillDestination: "skills",
		Files:            []BridgeFile{{Path: ".claude-plugin/plugin.json", Body: []byte("{\"name\":\"fixture\"}\n"), Mode: 0o600}},
	}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	for path, wantMode := range map[string]os.FileMode{
		"skills/review/SKILL.md":         0o600,
		"skills/review/scripts/check.sh": 0o700,
		".claude-plugin/plugin.json":     0o600,
		"bridge-manifest.json":           0o600,
	} {
		info, err := os.Stat(filepath.Join(finalDir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if info.Mode().Perm() != wantMode {
			t.Fatalf("%s mode = %#o, want %#o", path, info.Mode().Perm(), wantMode)
		}
	}
	info, err := os.Stat(finalDir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("bridge dir mode = %#o, %v", info.Mode().Perm(), err)
	}
	body, err := os.ReadFile(filepath.Join(finalDir, "bridge-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest BridgeManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	if got := manifest.Skills[0].ClientVersion; got != "0.45.2" {
		t.Fatalf("bridge client version = %q, want producing Store version", got)
	}
}

func TestPrepareImageBridgeReusesValidPublishedBridgeWithoutWrites(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	l := New(t.TempDir(), "worker")
	finalDir, _ := l.ImageBridgeDir(strings.Repeat("c", 64), "1", "opencode")
	plan := BridgePlan{SkillDestination: "skills", Files: []BridgeFile{{Path: "opencode.json", Body: []byte("{}\n"), Mode: 0o600}}}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(finalDir, "bridge-manifest.json")
	// Backdate the manifest so any rewrite shows as a new mtime without
	// waiting for the clock to tick.
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(manifestPath, past, past); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("valid bridge was rewritten: before=%v after=%v", before.ModTime(), after.ModTime())
	}
}

func TestPrepareImageBridgeRebuildsInvalidPublishedBridge(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	l := New(t.TempDir(), "worker")
	finalDir, _ := l.ImageBridgeDir(strings.Repeat("d", 64), "1", "claude")
	plan := BridgePlan{SkillDestination: "skills"}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(finalDir, "skills", "review", "SKILL.md"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(finalDir, "skills", "review", "SKILL.md"))
	if err != nil || !strings.Contains(string(body), "name: review") {
		t.Fatalf("bridge was not rebuilt: %q, %v", body, err)
	}
}

func TestPrepareImageBridgeRejectsManifestedUnexpectedGeneratedFile(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	finalDir, _ := New(t.TempDir(), "worker").ImageBridgeDir(strings.Repeat("2", 64), "1", "claude")
	plan := BridgePlan{SkillDestination: "skills"}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	extraBody := []byte("unexpected")
	if err := os.WriteFile(filepath.Join(finalDir, "extra.json"), extraBody, 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(finalDir, "bridge-manifest.json")
	body, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest BridgeManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Files["extra.json"] = fileRecord(extraBody, 0o600)
	body, err = json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(body, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(finalDir, "extra.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected generated file survived validation: %v", err)
	}
}

func TestPrepareImageBridgeRejectsUnsafeSourceAndPlanPaths(t *testing.T) {
	t.Parallel()
	t.Run("source symlink", func(t *testing.T) {
		source, expected := bridgeFixture(t)
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(source, "review", "leak")); err != nil {
			t.Fatal(err)
		}
		finalDir, _ := New(t.TempDir(), "worker").ImageBridgeDir(strings.Repeat("e", 64), "1", "claude")
		if err := PrepareImageBridge(source, finalDir, expected, BridgePlan{SkillDestination: "skills"}); err == nil {
			t.Fatal("accepted source symlink")
		}
	})
	t.Run("generated escape", func(t *testing.T) {
		source, expected := bridgeFixture(t)
		root := t.TempDir()
		finalDir, _ := New(root, "worker").ImageBridgeDir(strings.Repeat("f", 64), "1", "claude")
		plan := BridgePlan{SkillDestination: "skills", Files: []BridgeFile{{Path: "../escape", Body: []byte("x"), Mode: 0o600}}}
		if err := PrepareImageBridge(source, finalDir, expected, plan); err == nil {
			t.Fatal("accepted generated path escape")
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(finalDir), "escape")); !os.IsNotExist(err) {
			t.Fatalf("escape path was written: %v", err)
		}
	})
}

func TestPrepareImageBridgeConcurrentIdenticalPublishSucceeds(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	finalDir, _ := New(t.TempDir(), "worker").ImageBridgeDir(strings.Repeat("1", 64), "1", "codex")
	plan := BridgePlan{SkillDestination: "plugin/skills", Files: []BridgeFile{{Path: "plugin/plugin.json", Body: []byte("{}\n"), Mode: 0o600}}}
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- PrepareImageBridge(source, finalDir, expected, plan)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(finalDir, "bridge-manifest.json")); err != nil {
		t.Fatal(err)
	}
}

// TestValidateBridgePlanRejectsBareDotDot is the regression test for the bridge
// path cleaner that accepted a bare ".." as a skill destination or file path.
func TestValidateBridgePlanRejectsBareDotDot(t *testing.T) {
	t.Parallel()
	for _, plan := range []BridgePlan{
		{SkillDestination: ".."},
		{SkillDestination: "skills", Files: []BridgeFile{{Path: "..", Body: []byte("x"), Mode: 0o600}}},
		{SkillDestination: "skills", Files: []BridgeFile{{Path: "a/..", Body: []byte("x"), Mode: 0o600}}},
		{SkillDestination: "skills", Files: []BridgeFile{{Path: "a\x00b", Body: []byte("x"), Mode: 0o600}}},
	} {
		if _, _, err := validateBridgePlan(plan); err == nil {
			t.Fatalf("validateBridgePlan(%+v) accepted an escaping path", plan)
		}
	}
	if _, _, err := validateBridgePlan(BridgePlan{SkillDestination: "skills", Files: []BridgeFile{{Path: "..config", Body: []byte("x"), Mode: 0o600}}}); err != nil {
		t.Fatalf("a name starting with two dots must stay valid: %v", err)
	}
}

type bridgeRename struct{ from, to string }

// recordBridgeRenames replaces renameBridge for one test. Tests that call it do
// not run in parallel, because the hook is package-wide.
func recordBridgeRenames(t *testing.T, before func(from, to string)) *[]bridgeRename {
	t.Helper()
	var mu sync.Mutex
	renames := &[]bridgeRename{}
	t.Cleanup(func() { renameBridge = os.Rename })
	renameBridge = func(from, to string) error {
		if before != nil {
			before(from, to)
		}
		err := os.Rename(from, to)
		if err == nil {
			mu.Lock()
			*renames = append(*renames, bridgeRename{from, to})
			mu.Unlock()
		}
		return err
	}
	return renames
}

func tamperedBridge(t *testing.T) (source, finalDir string, expected []agentskills.Metadata, plan BridgePlan) {
	t.Helper()
	source, expected = bridgeFixture(t)
	finalDir, _ = New(t.TempDir(), "worker").ImageBridgeDir(strings.Repeat("e", 64), "1", "claude")
	plan = BridgePlan{SkillDestination: "skills"}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(finalDir, "skills", "review", "SKILL.md"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	return source, finalDir, expected, plan
}

func TestPrepareImageBridgeReplacesInvalidBridgeWithOneRename(t *testing.T) {
	source, finalDir, expected, plan := tamperedBridge(t)
	attempts := 0
	renames := recordBridgeRenames(t, func(string, string) { attempts++ })
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(finalDir)
	backup := filepath.Join(parent, ".claude-invalid-")
	if attempts != 2 || len(*renames) != 2 || (*renames)[0].from != finalDir || !strings.HasPrefix((*renames)[0].to, backup) || (*renames)[1].to != finalDir {
		t.Fatalf("attempts=%d renames=%+v, want the invalid bridge moved aside once, then the stage moved in", attempts, *renames)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "claude" {
		t.Fatalf("bridge parent holds %v, want only the published bridge", entries)
	}
}

func TestPrepareImageBridgeRetriesTakenBackupName(t *testing.T) {
	source, finalDir, expected, plan := tamperedBridge(t)
	taken := ""
	renames := recordBridgeRenames(t, func(from, to string) {
		if from == finalDir && taken == "" {
			taken = to
			if err := os.MkdirAll(filepath.Join(to, "occupied"), 0o700); err != nil {
				t.Error(err)
			}
		}
	})
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	if taken == "" || len(*renames) != 2 || (*renames)[0].from != finalDir || (*renames)[0].to == taken {
		t.Fatalf("taken=%q renames=%+v, want a second backup name", taken, *renames)
	}
	if _, err := os.Stat(filepath.Join(taken, "occupied")); err != nil {
		t.Fatalf("the occupied name was disturbed: %v", err)
	}
}

// addOpenCodeInstallFiles writes what opencode installs into each config
// directory when it loads a plugin: @opencode-ai/plugin with its manifest,
// lock files and .gitignore, owned by opencode with its own modes.
func addOpenCodeInstallFiles(t *testing.T, root string) {
	t.Helper()
	pkg := filepath.Join(root, "node_modules", "@opencode-ai", "plugin")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"node_modules/@opencode-ai/plugin/index.js": "export {}\n",
		"package.json":      "{\"dependencies\":{}}\n",
		"package-lock.json": "{}\n",
		"bun.lock":          "{}\n",
		".gitignore":        "node_modules\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenCodeBridgeIgnoresOpenCodeInstallFilesAtRoot(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	l := New(t.TempDir(), "worker")
	finalDir, _ := l.ImageBridgeDir(strings.Repeat("e", 64), "1", "opencode")
	plan := BridgePlan{SkillDestination: "skills", Files: []BridgeFile{{Path: "opencode.json", Body: []byte("{}\n"), Mode: 0o600}}}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	addOpenCodeInstallFiles(t, finalDir)
	if err := validatePublishedBridge(finalDir, expected, plan); err != nil {
		t.Fatalf("opencode install files made the bridge invalid: %v", err)
	}
	manifestPath := filepath.Join(finalDir, "bridge-manifest.json")
	before, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(manifestPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("bridge with opencode install files was rebuilt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(finalDir, "node_modules", "@opencode-ai", "plugin", "index.js")); err != nil {
		t.Fatalf("opencode install files were removed: %v", err)
	}
}

func TestOpenCodeBridgeStillRejectsOtherChanges(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	plan := BridgePlan{SkillDestination: "skills", Files: []BridgeFile{{Path: "opencode.json", Body: []byte("{}\n"), Mode: 0o600}}}
	for name, change := range map[string]func(t *testing.T, root string){
		"extra root file": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "extra.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"install file below the root": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "skills", "package.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"node_modules below the root": func(t *testing.T, root string) {
			addOpenCodeInstallFiles(t, filepath.Join(root, "skills", "review"))
		},
		"changed skill file": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "skills", "review", "SKILL.md"), []byte("tampered"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"skill directory mode": func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "skills", "review"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"generated file mode": func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "opencode.json"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := New(t.TempDir(), "worker")
			finalDir, _ := l.ImageBridgeDir(strings.Repeat("f", 64), "1", "opencode")
			if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
				t.Fatal(err)
			}
			addOpenCodeInstallFiles(t, finalDir)
			change(t, finalDir)
			if err := validatePublishedBridge(finalDir, expected, plan); err == nil {
				t.Fatal("changed opencode bridge validated")
			}
		})
	}
}

func TestNonOpenCodeBridgeRejectsOpenCodeInstallFiles(t *testing.T) {
	t.Parallel()
	source, expected := bridgeFixture(t)
	for _, harness := range []string{"claude", "codex"} {
		l := New(t.TempDir(), "worker")
		finalDir, _ := l.ImageBridgeDir(strings.Repeat("a", 64), "1", harness)
		plan := BridgePlan{SkillDestination: "skills"}
		if err := PrepareImageBridge(source, finalDir, expected, plan); err != nil {
			t.Fatal(err)
		}
		addOpenCodeInstallFiles(t, finalDir)
		if err := validatePublishedBridge(finalDir, expected, plan); err == nil {
			t.Fatalf("%s bridge accepted opencode install files", harness)
		}
	}
}
