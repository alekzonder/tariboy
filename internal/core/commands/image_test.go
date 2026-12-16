package commands

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func localCtx(t *testing.T) *dispatch.Ctx {
	t.Helper()
	base := t.TempDir()
	s := storetest.OpenAt(t, filepath.Join(base, "state.db"))
	return &dispatch.Ctx{
		Store:      s,
		BaseDir:    base,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Operations: testOperations(t, s.DB, base),
	}
}

// testOperations is an operations runner that the test stops at its end.
func testOperations(t *testing.T, db *sql.DB, base string) *operations.Runner {
	t.Helper()
	runner := operations.NewRunner(context.Background(), &operations.Store{DB: db, Dir: filepath.Join(base, "operations")}, nil, nil)
	t.Cleanup(runner.Shutdown)
	return runner
}

func installDisabledModule(t *testing.T, c *dispatch.Ctx, name string) {
	t.Helper()
	version := "1.0.0"
	dir := filepath.Join(c.BaseDir, "modules", name, version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + name + `","version":"` + version + `","protocol_version":1,"types":["tool"],"exec":"run.sh","channels":{"publish":[],"subscribe":[]}}`
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.BaseDir, "modules", name, "active-version"), []byte(version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := modulehost.NewStore(c.Store, time.Now)
	if err := store.Upsert(modulehost.Record{Name: name, Version: version, ProtocolVersion: 1, Types: []string{"tool"}, Exec: "run.sh", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetActiveVersion(name, version); err != nil {
		t.Fatal(err)
	}
}

// cmdHandler returns any registered command's handler without asserting on its
// HTTP disposition.
// cmdHandler returns the command's handler behind registry.Call, so a test sees
// the same argument binding as the daemon.
// testRegistry is one registry for the whole test binary. BuildRegistry
// reflects the result schema of every command, so building it per lookup made
// the golden tests slow. Lookups only read it, so parallel tests share it.
// Tests that check the registry itself still call BuildRegistry.
var testRegistry = sync.OnceValue(BuildRegistry)

func cmdHandler(t *testing.T, path string) func(*dispatch.Ctx, registry.Params) (any, error) {
	t.Helper()
	cmd, ok := testRegistry().Get(path)
	if !ok {
		t.Fatalf("command %s not registered", path)
	}
	return func(c *dispatch.Ctx, p registry.Params) (any, error) {
		if path != "image.build" {
			return registry.Call(c, context.Background(), cmd, p)
		}
		// A build answers with its operation; these tests check the build
		// itself, so they wait for it and read its result.
		waited := registry.Params{"wait": true}
		for key, value := range p {
			waited[key] = value
		}
		result, err := registry.Call(c, context.Background(), cmd, waited)
		if err != nil {
			return nil, err
		}
		op := result.(OperationStarted).Operation
		return *op.ImageResult, nil
	}
}

func writeExample(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	yaml := "schema_version: 2\nprompts:\n  - file: ./task.md\n"
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "task.md"), []byte("BE A TEST AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func checkImageBuildDirEmpty(t *testing.T, c *dispatch.Ctx) {
	t.Helper()
	if entries, err := os.ReadDir(imageBuildRoot(c)); err != nil || len(entries) != 0 {
		t.Fatalf("want empty image-build directory, got %v, %v", entries, err)
	}
}

func TestImageBuildExtendsCleansUpAfterFreezeFailure(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := t.TempDir()
	writeFiles(t, src, map[string]string{
		"parent/Tariboyfile.yaml": "schema_version: 2\n",
		"child/Tariboyfile.yaml":  "schema_version: 2\nextends: [../parent]\n",
	})
	// Block snapshot creation after the layers have been assembled.
	writeFiles(t, c.BaseDir, map[string]string{"image-source-snapshots": "blocked"})
	_, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "child", "path": filepath.Join(src, "child")})
	userErrorCode(t, err, "bad_source_path", "image-source-snapshots")
	checkImageBuildDirEmpty(t, c)
}

func TestImageBuildRejectsSchemaV1Source(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := cmdHandler(t, "image.build")(localCtx(t), registry.Params{"tag": "legacy:latest", "path": dir})
	if err == nil || !strings.Contains(err.Error(), "schema 2") {
		t.Fatalf("image.build error = %v, want schema 2 migration", err)
	}
}

func TestImageCommandLifecycle(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)

	res, err := cmdHandler(t, "image.build")(c, registry.Params{"tag": "demo:latest", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(ImageBuildResult)
	if m.Name != "demo" || m.Tag != "latest" || m.Digest == "" {
		t.Fatalf("build result: %v", m)
	}

	ls, err := cmdHandler(t, "image.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if ls.(ImageListResult).Count != 1 {
		t.Fatalf("ls: %v", ls)
	}

	pr, err := cmdHandler(t, "image.prompt")(c, registry.Params{"ref": "demo:latest"})
	if err != nil {
		t.Fatal(err)
	}
	if s := pr.(ImagePromptResult).Prompt; !strings.Contains(s, "BE A TEST AGENT") {
		t.Fatalf("prompt missing source content: %q", s)
	}

	if _, err := cmdHandler(t, "image.inspect")(c, registry.Params{"ref": "demo:latest"}); err != nil {
		t.Fatal(err)
	}

	if _, err := cmdHandler(t, "image.rm")(c, registry.Params{"ref": "demo:latest"}); err != nil {
		t.Fatal(err)
	}
	ls, _ = cmdHandler(t, "image.ls")(c, registry.Params{})
	if ls.(ImageListResult).Count != 0 {
		t.Fatalf("image not removed: %v", ls)
	}

	// error surfaces as api.UserError
	if _, err := cmdHandler(t, "image.prompt")(c, registry.Params{"ref": "ghost:latest"}); err == nil {
		t.Fatal("prompt of absent image should error")
	}
}

func TestImageBuildV2RequiresNameAndDefaultsTag(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 2\ncapabilities: []\nprompts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"path": src}); err == nil {
		t.Fatal("missing name accepted")
	}
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "transparent", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(ImageBuildResult)
	if got.Name != "transparent" || got.Tag != "latest" {
		t.Fatalf("result = %#v", got)
	}
	manifest, err := imageStore(c).Inspect(image.Ref{Name: "transparent", Tag: "latest"})
	if err != nil || manifest.SchemaVersion != 2 {
		t.Fatalf("manifest = %#v, %v", manifest, err)
	}
}

func TestImageBuildUsesSourceVersionUnlessTagExplicit(t *testing.T) {
	t.Parallel()
	for _, explicit := range []string{"", "latest", "custom"} {
		c := localCtx(t)
		src := t.TempDir()
		if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 2\nimage_version: 1.2.3-RC.1+build.7\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p := registry.Params{"name": "versioned", "path": src}
		want := "1.2.3-RC.1+build.7"
		if explicit != "" {
			p["tag"] = explicit
			want = explicit
		}
		result, err := cmdHandler(t, "image.build")(c, p)
		if err != nil {
			t.Fatal(err)
		}
		if got := result.(ImageBuildResult).Tag; got != want {
			t.Fatalf("tag = %v, want %s", got, want)
		}
		if _, err := imageStore(c).Inspect(image.Ref{Name: "versioned", Tag: want}); err != nil {
			t.Fatal(err)
		}
		_, latestErr := imageStore(c).Inspect(image.Ref{Name: "versioned", Tag: "latest"})
		_, versionErr := imageStore(c).Inspect(image.Ref{Name: "versioned", Tag: "1.2.3-RC.1+build.7"})
		switch explicit {
		case "":
			if latestErr != nil || versionErr != nil {
				t.Fatalf("default build refs: latest err=%v, version err=%v", latestErr, versionErr)
			}
		case "latest":
			if versionErr == nil {
				t.Fatal("explicit latest unexpectedly published the source version")
			}
		case "custom":
			if latestErr == nil || versionErr == nil {
				t.Fatalf("explicit custom build refs: latest err=%v, version err=%v", latestErr, versionErr)
			}
		}
	}
}

func TestImageBuildV2PackagesSiblingSkill(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	root := t.TempDir()
	source := filepath.Join(root, "store", "images", "reviewer")
	skill := filepath.Join(root, "store", "skills", "review")
	body := []byte("---\nname: review\ndescription: Review changes.\n---\nOriginal skill\n")
	for _, dir := range []string{source, skill} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte("schema_version: 2\ncapabilities: []\nskills:\n  - dir: ../../skills/review\nprompts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	params := registry.Params{"name": "reviewer", "tag": "v1", "path": source}
	for _, command := range []string{"image.validate", "image.build"} {
		result, err := cmdHandler(t, command)(c, params)
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		if command == "image.validate" && !result.(ImageValidateResult).Valid {
			t.Fatalf("validation failed: %+v", result)
		}
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "reviewer", Tag: "v1"}
	got, err := imageStore(c).ReadFile(ref, "skills/review/SKILL.md")
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("packaged skill = %q, %v", got, err)
	}
	manifest, err := imageStore(c).Inspect(ref)
	if err != nil || len(manifest.Skills) != 1 || manifest.Skills[0].Source != "../../skills/review" || manifest.Skills[0].Category != "source" {
		t.Fatalf("skill provenance = %+v, %v", manifest.Skills, err)
	}
	snapshots := imageSnapshotStore(c)
	snapshot, found, err := snapshots.Lookup(context.Background(), ref.String())
	if err != nil || !found {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	frozen, err := snapshots.Open(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	if err := filepath.WalkDir(frozen, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == "SKILL.md" {
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, body) {
				t.Fatalf("snapshot skill = %q, %v", data, err)
			}
			count++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("snapshot contains %d skill files, want 1", count)
	}
}

func TestImageBuildRebuildsExistingTag(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	first, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": "latest", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("UPDATED TEST AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": "latest", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	if first.(ImageBuildResult).Digest == second.(ImageBuildResult).Digest {
		t.Fatal("rebuild kept the old digest")
	}
}

func TestImageBuildUpdatesImportedAndRetaggedRefs(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		seed func(*testing.T, *image.Store, image.Ref) string
	}{
		{name: "import", seed: func(t *testing.T, target *image.Store, ref image.Ref) string {
			t.Helper()
			source := &image.Store{Dir: t.TempDir()}
			parsed, err := imagefile.ParseV2(writeExample(t))
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := image.BuildV2(parsed, imagefile.ResolveRoots{}, ref, source, time.Now, nil)
			if err != nil {
				t.Fatal(err)
			}
			archive, err := source.ArchiveBytes(ref)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := target.InstallArchive(ref, archive); err != nil {
				t.Fatal(err)
			}
			return manifest.Digest
		}},
		{name: "retag", seed: func(t *testing.T, target *image.Store, ref image.Ref) string {
			t.Helper()
			sourceStore := &image.Store{Dir: t.TempDir()}
			sourceRef := image.Ref{Name: "portable-source", Tag: "v1"}
			parsed, err := imagefile.ParseV2(writeExample(t))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := image.BuildV2(parsed, imagefile.ResolveRoots{}, sourceRef, sourceStore, time.Now, nil); err != nil {
				t.Fatal(err)
			}
			archive, err := sourceStore.ArchiveBytes(sourceRef)
			if err != nil {
				t.Fatal(err)
			}
			retagged, err := target.RetagArchive(sourceRef, ref, archive)
			if err != nil {
				t.Fatal(err)
			}
			return retagged.Digest
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := localCtx(t)
			ref := image.Ref{Name: test.name + "ed", Tag: "v1"}
			before := test.seed(t, imageStore(c), ref)
			source := writeExample(t)
			if err := os.WriteFile(filepath.Join(source, "task.md"), []byte("updated image"), 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": source})
			if err != nil {
				t.Fatal(err)
			}
			digest := result.(ImageBuildResult).Digest
			current, inspectErr := imageStore(c).Inspect(ref)
			if inspectErr != nil || digest == before || current.Digest != digest {
				t.Fatalf("updated ref: manifest=%#v err=%v", current, inspectErr)
			}
		})
	}
}

func portableService(c *dispatch.Ctx) imageportable.Service {
	return imageportable.Service{
		StagingRoot: filepath.Join(c.BaseDir, "image-imports"),
		Artifacts:   imageartifact.Service{Images: imageStore(c), Provenance: imageprovenance.Store{DB: c.Store.DB}},
	}
}

func TestImageBuildUpdatesImportedRefAfterRefRemoval(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src}); err != nil {
		t.Fatal(err)
	}
	portable := portableService(c)
	var artifact bytes.Buffer
	if err := portable.Export(context.Background(), ref.String(), &artifact); err != nil {
		t.Fatal(err)
	}
	if err := imageStore(c).Remove(ref); err != nil {
		t.Fatal(err)
	}
	preview, err := portable.Preview(context.Background(), bytes.NewReader(artifact.Bytes()), int64(artifact.Len()))
	if err != nil {
		t.Fatal(err)
	}
	imported, err := portable.Apply(context.Background(), preview.ImportID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("new ordinary lifecycle"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err != nil {
		t.Fatal(err)
	}
	digest := result.(ImageBuildResult).Digest
	current, inspectErr := imageStore(c).Inspect(ref)
	if inspectErr != nil || digest == imported.Digest || current.Digest != digest {
		t.Fatalf("updated import: manifest=%#v err=%v", current, inspectErr)
	}
}

func TestArtifactImportOverBuildHidesStaleProvenance(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": writeExample(t)}); err != nil {
		t.Fatal(err)
	}

	origin := t.TempDir()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "prompt.md"), []byte("uploaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	originStore := &image.Store{Dir: filepath.Join(origin, "images")}
	if _, err := image.BuildV2(&imagefile.V2{SchemaVersion: 2, Dir: source, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}, imagefile.ResolveRoots{}, ref, originStore, time.Now, nil); err != nil {
		t.Fatal(err)
	}
	var artifact bytes.Buffer
	exporter := imageportable.Service{
		StagingRoot: filepath.Join(origin, "imports"),
		Artifacts:   imageartifact.Service{Images: originStore},
	}
	if err := exporter.Export(context.Background(), ref.String(), &artifact); err != nil {
		t.Fatal(err)
	}
	portable := portableService(c)
	preview, err := portable.Preview(context.Background(), bytes.NewReader(artifact.Bytes()), int64(artifact.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := portable.Apply(context.Background(), preview.ImportID, ""); err != nil {
		t.Fatal(err)
	}

	result, err := cmdHandler(t, "image.provenance")(c, registry.Params{"ref": ref.String()})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.(ImageProvenance); got.SourceCWD.Valid || got.SourceAvailable || got.Digest != nil {
		t.Fatalf("stale provenance exposed: %#v", got)
	}
	listed, err := cmdHandler(t, "image.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range listed.(ImageListResult).Images {
		if item.Name == ref.Name && item.Tag == ref.Tag {
			if item.SourceCWD != nil {
				t.Fatalf("image list exposed stale provenance: %#v", item)
			}
			return
		}
	}
	t.Fatal("updated image missing from list")
}

func TestImageBuildMigratesUnmarkedOrdinaryRefWithMatchingProvenance(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "legacy", Tag: "latest"}
	parsed, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	first, err := image.BuildV2(parsed, imagefile.ResolveRoots{}, ref, imageStore(c), time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := imageSnapshotStore(c).Capture(context.Background(), ref.String(), first.Digest, ref.Name, src); err != nil {
		t.Fatal(err)
	}
	if err := (imageprovenance.Store{DB: c.Store.DB}).Upsert(imageprovenance.Record{Ref: ref.String(), Digest: first.Digest, SourceCWD: src, BuiltAt: first.BuiltAt}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("legacy rebuild"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err != nil {
		t.Fatal(err)
	}
	if result.(ImageBuildResult).Digest == first.Digest {
		t.Fatalf("legacy ref was not rebuilt: %#v", result)
	}
}

func TestImageBuildMultipleTags(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	result, err := cmdHandler(t, "image.build")(c, registry.Params{
		"name": "reviewer", "tag": []string{"latest", "v2"}, "path": writeExample(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	built := result.(ImageBuildResult)
	if len(built.Images) != 2 || built.Name != "" || built.Layers != nil {
		t.Fatalf("images = %#v", result)
	}
	for _, tag := range []string{"latest", "v2"} {
		if !imageStore(c).Exists(image.Ref{Name: "reviewer", Tag: tag}) {
			t.Fatalf("reviewer:%s was not published", tag)
		}
	}
}

type persistedImageBuildState struct {
	files          map[string]string
	snapshotDigest string
	provenance     imageprovenance.Record
	provenanceOK   bool
}

func persistedImageState(t *testing.T, c *dispatch.Ctx, refs ...image.Ref) persistedImageBuildState {
	t.Helper()
	files := map[string]string{}
	root := imageStore(c).Dir
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatal(err)
		}
		if entry.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			t.Fatal(relErr)
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	state := persistedImageBuildState{files: files}
	if len(refs) == 1 {
		_ = c.Store.DB.QueryRow(`SELECT image_digest FROM image_source_snapshots WHERE image_ref=?`, refs[0].String()).Scan(&state.snapshotDigest)
		state.provenance, state.provenanceOK, _ = (imageprovenance.Store{DB: c.Store.DB}).Get(refs[0].String())
	}
	return state
}

func TestImageBuildRollsBackEveryTagWhenSecondMetadataWriteFails(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "existing"}[existing], func(t *testing.T) {
			c := localCtx(t)
			src := writeExample(t)
			refs := []image.Ref{{Name: "reviewer", Tag: "latest"}, {Name: "reviewer", Tag: "v2"}}
			if existing {
				if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": []string{"latest", "v2"}, "path": src}); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("updated batch"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			beforeFiles := persistedImageState(t, c).files
			beforeMetadata := []persistedImageBuildState{persistedImageState(t, c, refs[0]), persistedImageState(t, c, refs[1])}
			if _, err := c.Store.DB.Exec(`CREATE TRIGGER reject_second_tag_provenance BEFORE INSERT ON image_provenance WHEN NEW.ref='reviewer:v2' BEGIN SELECT RAISE(FAIL, 'blocked'); END`); err != nil {
				t.Fatal(err)
			}
			if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": []string{"latest", "v2"}, "path": src}); err == nil {
				t.Fatal("multi-tag build succeeded despite second metadata failure")
			}
			afterFiles := persistedImageState(t, c).files
			afterMetadata := []persistedImageBuildState{persistedImageState(t, c, refs[0]), persistedImageState(t, c, refs[1])}
			for i := range beforeMetadata {
				beforeMetadata[i].files = nil
				afterMetadata[i].files = nil
			}
			if !reflect.DeepEqual(afterFiles, beforeFiles) || !reflect.DeepEqual(afterMetadata, beforeMetadata) {
				t.Fatalf("batch rollback mismatch\nfiles before=%v\nfiles after=%v\nmetadata before=%#v\nmetadata after=%#v", beforeFiles, afterFiles, beforeMetadata, afterMetadata)
			}
		})
	}
}

func TestImageBuildRejectsDuplicateAndReservedTagsBeforePublishing(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		tags []string
	}{
		{name: "reviewer", tags: []string{"latest", "latest"}},
		{name: "bare", tags: []string{"latest", "v2"}},
	} {
		t.Run(test.name+"-"+strings.Join(test.tags, "-"), func(t *testing.T) {
			c := localCtx(t)
			_, err := cmdHandler(t, "image.build")(c, registry.Params{
				"name": test.name, "tag": test.tags, "path": writeExample(t),
			})
			if err == nil {
				t.Fatal("invalid tags were accepted")
			}
			if imageStore(c).Exists(image.Ref{Name: test.name, Tag: "latest"}) {
				t.Fatal("a tag was published before validation completed")
			}
		})
	}
}

func TestImageBuildWaitsForImageStoreLock(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	locked := make(chan error, 1)
	go func() {
		locked <- image.WithStoreLock(func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	done := make(chan error, 1)
	go func() {
		_, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": "latest", "path": writeExample(t)})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("build ignored the image store lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-locked; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A build locks only its own image name: another name's lock does not delay
// it, its own name's lock does. The image locks are process-wide, so this test
// does not run in parallel: a parallel test waiting for the store lock would
// hold back the build's read of it while this test holds another name.
func TestImageBuildLocksOnlyItsName(t *testing.T) {
	c := localCtx(t)
	src := writeExample(t)
	build := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": "latest", "path": src})
			done <- err
		}()
		return done
	}

	// The first build migrates the store under the store lock.
	if err := <-build(); err != nil {
		t.Fatal(err)
	}

	var once sync.Once
	unlockOther := image.LockRef("other")
	release := func() { once.Do(unlockOther) }
	defer release()
	select {
	case err := <-build():
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("build waited for another image name")
	}
	release()

	var ownOnce sync.Once
	unlockOwn := image.LockRef("reviewer")
	releaseOwn := func() { ownOnce.Do(unlockOwn) }
	defer releaseOwn()
	done := build()
	select {
	case err := <-done:
		t.Fatalf("build ignored its own image name lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	releaseOwn()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAgentImageAssignmentWaitsForPublicationRollback(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	firstResult, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err != nil {
		t.Fatal(err)
	}
	first := firstResult.(ImageBuildResult).Digest
	if err := agent.NewStore(c.Store).Create(agent.Agent{Name: "worker", ImageRef: "other:latest", ImageDigest: "other"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("uncommitted candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	published := make(chan error, 1)
	release := make(chan struct{})
	locked := make(chan error, 1)
	go func() {
		locked <- image.WithRefLock(ref.Name, func() error {
			_, buildErr := image.BuildV2(parsed, imagefile.ResolveRoots{}, ref, imageStore(c), time.Now, nil)
			published <- buildErr
			if buildErr != nil {
				return buildErr
			}
			<-release
			return imageStore(c).SetTag(ref, first)
		})
	}()
	if err := <-published; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := cmdHandler(t, "agent.image.set")(c, registry.Params{"name": "worker", "image": ref.String()})
		done <- err
	}()
	returnedEarly := false
	select {
	case err := <-done:
		returnedEarly = true
		if err != nil {
			t.Errorf("assignment returned early with error: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-locked; err != nil {
		t.Fatal(err)
	}
	if !returnedEarly {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	pending, err := agent.NewStore(c.Store).PendingImage("worker")
	if returnedEarly || err != nil || pending.Ref != ref.String() || pending.Digest != first {
		t.Fatalf("assignment crossed rollback: early=%v pending=%+v err=%v want digest=%s", returnedEarly, pending, err, first)
	}
}

func TestImageRemoveWaitsForCommittedAssignment(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": writeExample(t)})
	if err != nil {
		t.Fatal(err)
	}
	digest := result.(ImageBuildResult).Digest
	entered := make(chan struct{})
	commitAssignment := make(chan struct{})
	locked := make(chan error, 1)
	go func() {
		locked <- image.WithStoreLock(func() error {
			close(entered)
			<-commitAssignment
			return agent.NewStore(c.Store).Create(agent.Agent{Name: "worker", ImageRef: ref.String(), ImageDigest: digest})
		})
	}()
	<-entered
	done := make(chan error, 1)
	go func() {
		_, err := cmdHandler(t, "image.rm")(c, registry.Params{"ref": ref.String()})
		done <- err
	}()
	returnedEarly := false
	var removeErr error
	select {
	case removeErr = <-done:
		returnedEarly = true
	case <-time.After(100 * time.Millisecond):
	}
	close(commitAssignment)
	if err := <-locked; err != nil {
		t.Fatal(err)
	}
	if !returnedEarly {
		removeErr = <-done
	}
	var userErr api.UserError
	if returnedEarly || !errors.As(removeErr, &userErr) || userErr.Code != "image_in_use" || !imageStore(c).Exists(ref) {
		t.Fatalf("remove crossed assignment commit: early=%v err=%#v exists=%v", returnedEarly, removeErr, imageStore(c).Exists(ref))
	}
}

func TestImageBuildRestoresExistingRefAndMetadataWhenProvenanceFails(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "reviewer", Tag: "latest"}
	first, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err != nil {
		t.Fatal(err)
	}
	firstDigest := first.(ImageBuildResult).Digest
	previousSnapshot, ok, err := imageSnapshotStore(c).Lookup(context.Background(), ref.String())
	if err != nil || !ok {
		t.Fatalf("previous snapshot = %#v, %v, %v", previousSnapshot, ok, err)
	}
	previousProvenance, ok, err := (imageprovenance.Store{DB: c.Store.DB}).Get(ref.String())
	if err != nil || !ok {
		t.Fatalf("previous provenance = %#v, %v, %v", previousProvenance, ok, err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("UPDATED TEST AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.Exec(`CREATE TRIGGER reject_image_provenance BEFORE INSERT ON image_provenance BEGIN SELECT RAISE(FAIL, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err == nil {
		t.Fatal("rebuild succeeded despite provenance failure")
	}
	current, err := imageStore(c).Inspect(ref)
	if err != nil || current.Digest != firstDigest {
		t.Fatalf("current = %#v, %v; want %s", current, err, firstDigest)
	}
	snapshot, ok, err := imageSnapshotStore(c).Lookup(context.Background(), ref.String())
	if err != nil || !ok || snapshot != previousSnapshot {
		t.Fatalf("snapshot = %#v, %v, %v; want %#v", snapshot, ok, err, previousSnapshot)
	}
	provenance, ok, err := (imageprovenance.Store{DB: c.Store.DB}).Get(ref.String())
	if err != nil || !ok || provenance.Ref != previousProvenance.Ref || provenance.Digest != previousProvenance.Digest || provenance.SourceCWD != previousProvenance.SourceCWD || provenance.BuiltAt != previousProvenance.BuiltAt {
		t.Fatalf("provenance = %#v, %v, %v; want %#v", provenance, ok, err, previousProvenance)
	}
}

func TestImageBuildRestoresRefWhenProvenanceFails(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "imported", Tag: "v1"}
	file, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	first, err := image.BuildV2(file, imagefile.ResolveRoots{}, ref, imageStore(c), time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := imageSnapshotStore(c).Capture(context.Background(), ref.String(), first.Digest, ref.Name, src); err != nil {
		t.Fatal(err)
	}
	if err := (imageprovenance.Store{DB: c.Store.DB}).Upsert(imageprovenance.Record{Ref: ref.String(), Digest: first.Digest, SourceCWD: src, BuiltAt: first.BuiltAt}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.Exec(`CREATE TRIGGER reject_imported_provenance BEFORE INSERT ON image_provenance BEGIN SELECT RAISE(FAIL, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src})
	if err == nil {
		t.Fatal("rebuild succeeded despite provenance failure")
	}
	current, err := imageStore(c).Inspect(ref)
	if err != nil || current.Digest != first.Digest {
		t.Fatalf("restored ref = %#v, %v", current, err)
	}
}

func TestImageBuildRecordsExplicitGitProvenance(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	result, err := cmdHandler(t, "image.build")(c, registry.Params{
		"name": "developer", "tag": "v1", "path": src,
		"repository-id": "tariboy", "git-commit": "97cf20ec0c8542f54b68904521be6a2ca85552a1",
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := result.(ImageBuildResult).Digest
	snapshot, ok, err := imageSnapshotStore(c).LookupDigest(context.Background(), digest)
	if err != nil || !ok {
		t.Fatalf("LookupDigest = ok %v, err %v", ok, err)
	}
	if snapshot.RepositoryID != "tariboy" || snapshot.GitCommit != "97cf20ec0c8542f54b68904521be6a2ca85552a1" {
		t.Fatalf("snapshot provenance = %+v", snapshot)
	}
	shown, err := cmdHandler(t, "image.provenance")(c, registry.Params{"ref": "developer:v1"})
	if err != nil {
		t.Fatal(err)
	}
	provenance := shown.(ImageProvenance)
	if provenance.RepositoryID == nil || *provenance.RepositoryID != "tariboy" || provenance.GitCommit == nil || *provenance.GitCommit != "97cf20ec0c8542f54b68904521be6a2ca85552a1" || provenance.SourceDigest == nil || *provenance.SourceDigest == "" {
		t.Fatalf("shown provenance = %#v", provenance)
	}
}

func TestImageBuildRejectsPartialGitProvenance(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	_, err := cmdHandler(t, "image.build")(c, registry.Params{
		"name": "developer", "tag": "v1", "path": writeExample(t), "repository-id": "tariboy",
	})
	var userErr api.UserError
	if !errors.As(err, &userErr) || userErr.Code != "bad_provenance" {
		t.Fatalf("error = %#v, want bad_provenance", err)
	}
}

func TestImageBuildRollsBackArtifactWhenProvenanceCannotCommit(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	if err := c.Store.Close(); err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "orphan", Tag: "latest"}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "tag": ref.Tag, "path": src}); err == nil {
		t.Fatal("build succeeded without durable provenance")
	}
	if imageStore(c).Exists(ref) {
		t.Fatal("published image survived failed provenance commit")
	}
}

func TestImageListReportsCurrentAndPendingAgents(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"tag": "shared:latest", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	digest := result.(ImageBuildResult).Digest
	as := agent.NewStore(c.Store)
	if err := as.Create(agent.Agent{Name: "active-worker", ImageRef: "shared:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "pending-worker", ImageRef: "other:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage("pending-worker", "shared:latest", digest); err != nil {
		t.Fatal(err)
	}

	listed, err := cmdHandler(t, "image.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	rows := listed.(ImageListResult).Images
	if len(rows) != 1 {
		t.Fatalf("images = %#v", rows)
	}
	if got := rows[0].CurrentAgents; !equalStrings(got, []string{"active-worker"}) {
		t.Fatalf("current_agents = %#v", got)
	}
	if got := rows[0].PendingAgents; !equalStrings(got, []string{"pending-worker"}) {
		t.Fatalf("pending_agents = %#v", got)
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestImageValidateV2ResolvesPromptFilesWithoutWritingArtifact(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte("schema_version: 2\ncapabilities: []\nprompts:\n  - file: ./missing.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": source, "name": "missing-layer"})
	if err != nil {
		t.Fatal(err)
	}
	result := got.(ImageValidateResult)
	if result.Valid {
		t.Fatalf("validate = %#v, want invalid", result)
	}
	images, err := imageStore(c).List()
	if err != nil || len(images) != 0 {
		t.Fatalf("validation wrote images: %#v, %v", images, err)
	}
}

func TestImageValidateChecksTargetRefAndAllowsExistingTag(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte("schema_version: 2\ncapabilities: []\nprompts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalid, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": source, "name": "bad/name", "tag": "latest"})
	if err != nil {
		t.Fatal(err)
	}
	if invalid.(ImageValidateResult).Valid {
		t.Fatalf("invalid target accepted: %#v", invalid)
	}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"path": source, "name": "taken", "tag": "v1"}); err != nil {
		t.Fatal(err)
	}
	collision, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": source, "name": "taken", "tag": "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if !collision.(ImageValidateResult).Valid {
		t.Fatalf("existing tag rejected: %#v", collision)
	}
}

func TestImageValidateV2ReturnsOrderedResolvedTemplate(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "role.md"), []byte("review carefully"), 0o600); err != nil {
		t.Fatal(err)
	}
	yaml := "schema_version: 2\ncapabilities: []\nprompts:\n  - runtime: one-shot\n  - file: ./role.md\n  - runtime: user-prompt\n"
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": source, "name": "ordered"})
	if err != nil {
		t.Fatal(err)
	}
	result := got.(ImageValidateResult)
	if !result.Valid {
		t.Fatalf("validate = %#v", result)
	}
	template := result.Template.ImagePromptTemplate
	if template == nil || len(template.Entries) != 3 {
		t.Fatalf("template = %#v", result.Template)
	}
	if template.Entries[0].Runtime != "one-shot" || template.Entries[1].Source != "./role.md" || template.Entries[1].Category != "source" || template.Entries[1].Size != int64(len("review carefully")) || template.Entries[1].SHA256 == "" || template.Entries[2].Runtime != "user-prompt" {
		t.Fatalf("entries = %#v", template.Entries)
	}
	if capabilities := result.Capabilities; capabilities == nil || len(capabilities) != 0 {
		t.Fatalf("capabilities = %#v", result.Capabilities)
	}
	images, err := imageStore(c).List()
	if err != nil || len(images) != 0 {
		t.Fatalf("validation wrote images: %#v, %v", images, err)
	}
}

func TestImageValidateV2ReturnsSkillMetadataAndDuplicateWarnings(t *testing.T) {
	// Sequential: sets HOME with t.Setenv.
	c := localCtx(t)
	source := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	writeSkill := func(root string) {
		t.Helper()
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: code-review\ndescription: Review changes safely.\n---\n# Review\n"
		if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(filepath.Join(source, "skills", "code-review"))
	writeSkill(filepath.Join(source, ".agents", "skills", "code-review"))
	yaml := "schema_version: 2\ncapabilities: []\nskills:\n  - dir: ./skills/code-review\nprompts: []\n"
	if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": source, "name": "reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	result := got.(ImageValidateResult)
	skills := result.Skills
	if len(skills) != 1 {
		t.Fatalf("skills = %#v", result.Skills)
	}
	skill := skills[0]
	if skill.Name != "code-review" || skill.Description != "Review changes safely." || skill.Source != "./skills/code-review" || skill.Category != "source" || skill.ArchiveRoot != "skills/code-review" || skill.FileCount != 1 || skill.Size <= 0 || len(skill.TreeSHA256) != 64 {
		t.Fatalf("skill = %#v", skill)
	}
	warnings := result.Warnings
	found := false
	for _, warning := range warnings {
		if warning.Path == "skills[0]" && warning.Message == "skill code-review is also visible in cwd scope; native harness precedence applies" {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestImageCommandsRejectReservedBareRef(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	_, err := cmdHandler(t, "image.build")(c, registry.Params{"tag": "bare:latest", "path": src})
	var userErr api.UserError
	if !errors.As(err, &userErr) || userErr.Code != "reserved_image" {
		t.Fatalf("reserved build error = %#v, want reserved_image", err)
	}

	imgFile, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "bare", Tag: "latest"}
	if _, err := image.BuildV2(imgFile, imagefile.ResolveRoots{}, ref, imageStore(c), time.Now, nil); err != nil {
		t.Fatal(err)
	}
	_, err = cmdHandler(t, "image.rm")(c, registry.Params{"ref": ref.String()})
	if !errors.As(err, &userErr) || userErr.Code != "reserved_image" {
		t.Fatalf("reserved remove error = %#v, want reserved_image", err)
	}
}

// basic is the Store's starter image: building, listing as exportable and
// removing basic:latest are ordinary operations.
func TestImageCommandsTreatBasicLatestAsOrdinary(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"tag": "basic:latest", "path": writeExample(t)}); err != nil {
		t.Fatalf("build basic:latest: %v", err)
	}
	out, err := cmdHandler(t, "image.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	items := out.(ImageListResult).Images
	if len(items) != 1 || items[0].Name != "basic" || !items[0].Exportable {
		t.Fatalf("image.ls = %#v, want exportable basic", items)
	}
	if _, err := cmdHandler(t, "image.rm")(c, registry.Params{"ref": "basic:latest"}); err != nil {
		t.Fatalf("remove basic:latest: %v", err)
	}
}

func TestImageRemoveRejectsActiveAndPendingRefsAndClearsProvenance(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	for _, ref := range []string{"active:latest", "pending:latest", "unused:latest"} {
		if _, err := cmdHandler(t, "image.build")(c, registry.Params{"tag": ref, "path": src}); err != nil {
			t.Fatal(err)
		}
	}
	as := agent.NewStore(c.Store)
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "active:latest"}); err != nil {
		t.Fatal(err)
	}
	pendingManifest, err := imageStore(c).Inspect(image.Ref{Name: "pending", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	if err := as.SetPendingImage("worker", "pending:latest", pendingManifest.Digest); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"active:latest", "pending:latest"} {
		_, err := cmdHandler(t, "image.rm")(c, registry.Params{"ref": ref})
		var userErr api.UserError
		if !errors.As(err, &userErr) || userErr.Code != "image_in_use" {
			t.Fatalf("remove %s error = %#v", ref, err)
		}
	}
	provenance := imageprovenance.Store{DB: c.Store.DB}
	if err := provenance.Upsert(imageprovenance.Record{Ref: "unused:latest", Digest: "digest", SourceCWD: t.TempDir(), BuiltAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if _, err := cmdHandler(t, "image.rm")(c, registry.Params{"ref": "unused:latest"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := provenance.Get("unused:latest"); err != nil || ok {
		t.Fatalf("provenance survived removal: ok=%v err=%v", ok, err)
	}
}

func TestImageListManifestVersion(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	for _, tc := range []struct{ name, version string }{{"versioned", "1.2.3"}, {"legacy", ""}} {
		src := writeExample(t)
		if tc.version != "" {
			if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 2\nimage_version: "+tc.version+"\nprompts:\n  - file: ./task.md\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": tc.name, "tag": "arbitrary", "path": src}); err != nil {
			t.Fatal(err)
		}
	}
	result, err := cmdHandler(t, "image.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	rows := result.(ImageListResult).Images
	seen := make(map[string]bool)
	for _, row := range rows {
		seen[row.Name] = true
		if row.Name == "versioned" && row.ImageVersion != "1.2.3" {
			t.Errorf("versioned row = %v, want manifest version 1.2.3", row)
		}
		if row.Name == "legacy" && row.ImageVersion != "" {
			t.Errorf("legacy row invented version: %v", row)
		}
	}
	if !seen["versioned"] || !seen["legacy"] {
		t.Fatalf("missing versioned or legacy image: %v", rows)
	}
}

// The production runner prepares PROMPT.md; only process creation is replaced.
// With no result file, the iteration stays running until the test releases it.
type heldImageSpawner struct{ started chan string }

func (s heldImageSpawner) Start(argv, _ []string, _ string) error {
	for i, arg := range argv {
		if arg == "--iteration-dir" && i+1 < len(argv) {
			s.started <- argv[i+1]
			return nil
		}
	}
	return errors.New("missing iteration directory")
}

func TestImageBuildDuringIterationPreservesActiveAndAdvancesNext(t *testing.T) {
	// Sequential: sets TARIBOY_* env with t.Setenv.
	for _, nextVersion := range []string{"1.1.0"} {
		t.Run(nextVersion, func(t *testing.T) {
			c := localCtx(t)
			runtime := t.TempDir()
			t.Setenv("TARIBOY_BASE_DIR", c.BaseDir)
			t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
			t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
			as := agentStore(c)
			src := t.TempDir()
			skillDir := filepath.Join(src, "whoami")
			if err := os.MkdirAll(skillDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: whoami\ndescription: Test identity.\n---\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ref := image.Ref{Name: "reviewer", Tag: "latest"}
			build := func(version, prompt string) image.Manifest {
				t.Helper()
				if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 2\nimage_version: "+version+"\ncapabilities:\n  - name: whoami\nskills:\n  - dir: ./whoami\nprompts:\n  - runtime: identity\n  - file: ./prompt.md\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(src, "prompt.md"), []byte(prompt), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := cmdHandler(t, "image.build")(c, registry.Params{"name": ref.Name, "path": src}); err != nil {
					t.Fatal(err)
				}
				latest, err := imageStore(c).Inspect(ref)
				if err != nil {
					t.Fatal(err)
				}
				versionTag, err := imageStore(c).Inspect(image.Ref{Name: ref.Name, Tag: version})
				if err != nil || latest.ImageVersion != version || versionTag.ImageVersion != version || latest.BuiltAt != versionTag.BuiltAt || latest.PromptTemplateSHA256 != versionTag.PromptTemplateSHA256 {
					t.Fatalf("default publication mismatch: latest=%+v version=%+v err=%v", latest, versionTag, err)
				}
				return latest
			}
			first := build("1.0.0", "OLD INSTRUCTIONS")
			spawner := heldImageSpawner{started: make(chan string, 2)}
			m := loop.NewManager(loop.ManagerConfig{
				AgentsDir: filepath.Join(c.BaseDir, "agents"), RuntimeDir: runtime,
				Store: as, ImgStore: imageStore(c), Log: c.Log, Clock: time.Now,
				Spawner: spawner, ShimBin: "/unused/fake-shim",
			})
			t.Cleanup(m.Shutdown)
			if _, err := m.Run(dispatch.RunSpec{Name: "worker", ImageRef: ref.String(), Harness: "stub"}); err != nil {
				t.Fatal(err)
			}
			start := func() string {
				t.Helper()
				if _, err := m.Exec("worker", ""); err != nil {
					t.Fatal(err)
				}
				select {
				case dir := <-spawner.started:
					return dir
				case <-time.After(3 * time.Second):
					iterations, _ := as.ListIterations("worker")
					t.Fatalf("iteration did not reach prepared launch: %+v", iterations)
					return ""
				}
			}
			finish := func(dir string) {
				t.Helper()
				id := filepath.Base(dir)
				if err := as.SetIterationDone(id, true); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(`{"exit_code":0}`), 0o600); err != nil {
					t.Fatal(err)
				}
				var it agent.Iteration
				var err error
				if !testutil.WaitFor(3*time.Second, func() bool {
					it, err = as.GetIteration("worker", id)
					return err == nil && it.Status == "done"
				}) {
					t.Fatalf("iteration did not finish: %+v err=%v", it, err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			aDir := start()
			aPrompt := read(filepath.Join(aDir, "PROMPT.md"))
			layout := agentdir.New(filepath.Join(c.BaseDir, "agents"), "worker")
			aTemplate := read(filepath.Join(layout.ImageDir(), "prompt", "template.json"))
			second := build(nextVersion, "NEW INSTRUCTIONS")
			if first.Digest == second.Digest {
				t.Fatal("changed bytes did not change digest")
			}
			if !bytes.Equal(aPrompt, read(filepath.Join(aDir, "PROMPT.md"))) || !bytes.Equal(aTemplate, read(filepath.Join(layout.ImageDir(), "prompt", "template.json"))) {
				t.Fatal("running iteration bytes changed during build")
			}
			if !bytes.Contains(aPrompt, []byte("OLD INSTRUCTIONS")) || !bytes.Contains(aPrompt, []byte("1.0.0")) || bytes.Contains(aPrompt, []byte("NEW INSTRUCTIONS")) {
				t.Fatalf("first prompt: %s", aPrompt)
			}
			active, err := as.GetIteration("worker", filepath.Base(aDir))
			if err != nil || active.Status != "running" || active.ImageDigest != first.Digest || active.ImageVersion != "1.0.0" || active.PromptTemplateSHA256 != first.PromptTemplateSHA256 {
				t.Fatalf("active snapshot changed: %+v err=%v", active, err)
			}
			preview := readAgentImageStatus(t, c)
			if preview.Current.ImageVersion != "1.0.0" || preview.Current.Digest != first.Digest || preview.Next.ImageVersion != nextVersion || preview.Next.Digest != second.Digest || preview.Pending.Ref != "" {
				t.Fatalf("preview during A: %+v", preview)
			}
			finish(aDir)
			bDir := start()
			bPrompt := read(filepath.Join(bDir, "PROMPT.md"))
			if !bytes.Contains(bPrompt, []byte("NEW INSTRUCTIONS")) || !bytes.Contains(bPrompt, []byte(nextVersion)) || bytes.Contains(bPrompt, []byte("OLD INSTRUCTIONS")) {
				t.Fatalf("second prompt: %s", bPrompt)
			}
			if bytes.Equal(aTemplate, read(filepath.Join(layout.ImageDir(), "prompt", "template.json"))) {
				t.Fatal("next iteration kept old template")
			}
			finish(bDir)
			secondIteration, err := as.GetIteration("worker", filepath.Base(bDir))
			if err != nil || secondIteration.ImageVersion != nextVersion || secondIteration.ImageDigest != second.Digest || secondIteration.PromptTemplateSHA256 != second.PromptTemplateSHA256 {
				t.Fatalf("second snapshot: %+v err=%v", secondIteration, err)
			}
			if !bytes.Equal(aPrompt, read(filepath.Join(aDir, "PROMPT.md"))) {
				t.Fatal("historical prompt overwritten")
			}
			// An unchanged latest keeps the same execution identity on another launch.
			cDir := start()
			finish(cDir)
			unchanged, err := as.GetIteration("worker", filepath.Base(cDir))
			if err != nil || unchanged.ImageDigest != second.Digest || unchanged.ImageVersion != nextVersion || unchanged.PromptTemplateSHA256 != second.PromptTemplateSHA256 {
				t.Fatalf("unchanged latest changed execution identity: %+v err=%v", unchanged, err)
			}
		})
	}
}

// TestImageBuildWithoutVersionBumpKeepsRefID records the identity rule: the
// ref id comes from name and image_version, so rebuilding the same version
// republishes the same ref instead of creating another generation.
// writeVersionedPrompt writes a Tariboyfile.yaml declaring image_version 1.0.0
// with prompt as its only layer.
func writeVersionedPrompt(t *testing.T, src, prompt string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 2\nimage_version: 1.0.0\nprompts:\n  - file: ./prompt.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "prompt.md"), []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertTagsAt(t *testing.T, c *dispatch.Ctx, digest, prompt string) {
	t.Helper()
	for _, tag := range []string{"1.0.0", "latest"} {
		ref := image.Ref{Name: "reviewer", Tag: tag}
		got, err := imageStore(c).Inspect(ref)
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := imageStore(c).RenderPrompt(ref)
		if err != nil || got.Digest != digest || !strings.Contains(rendered, prompt) {
			t.Fatalf("%s = %s %q (%v), want %s with %s", ref, got.Digest, rendered, err, digest, prompt)
		}
	}
}

func TestImageBuildSameVersionOtherContentConflicts(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := t.TempDir()
	writeVersionedPrompt(t, src, "FIRST")
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	first := result.(ImageBuildResult)
	writeVersionedPrompt(t, src, "SECOND")
	_, err = cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "path": src})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "image_version_conflict" || ue.Status != http.StatusConflict {
		t.Fatalf("err = %#v, want image_version_conflict with status 409", err)
	}
	for _, want := range []string{"reviewer:1.0.0", first.Digest, "image_version", "--force"} {
		if !strings.Contains(ue.Msg, want) {
			t.Fatalf("message %q does not name %q", ue.Msg, want)
		}
	}
	assertTagsAt(t, c, first.Digest, "FIRST")
}

func TestImageBuildForceReplacesVersionAndLogsEvent(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := t.TempDir()
	writeVersionedPrompt(t, src, "FIRST")
	result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "path": src})
	if err != nil {
		t.Fatal(err)
	}
	first := result.(ImageBuildResult)
	writeVersionedPrompt(t, src, "SECOND")
	started, err := callCommand(t, c, "image.build", registry.Params{"name": "reviewer", "path": src, "force": true, "initiator": "cli", "wait": true})
	if err != nil {
		t.Fatal(err)
	}
	op := started.(OperationStarted).Operation
	if op.Params["force"] != "true" {
		t.Fatalf("operation params = %v, want force=true", op.Params)
	}
	second := op.ImageResult.Digest
	if second == first.Digest {
		t.Fatal("forced build kept the old digest")
	}
	assertTagsAt(t, c, second, "SECOND")
	if _, err := imageStore(c).InspectPinned(image.Ref{Name: "reviewer", Tag: "1.0.0"}, first.Digest); err != nil {
		t.Fatalf("old archive lost: %v", err)
	}
	want := "image_version_forced ref=reviewer:1.0.0 version=1.0.0 old_digest=" + first.Digest + " new_digest=" + second + " initiator=cli"
	if log := operationLogText(t, c, op.ID); !strings.Contains(log, want) {
		t.Fatalf("operation log %q does not contain %q", log, want)
	}
}

func TestImageDetailRejectsChangedDigest(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	build := func() string {
		result, err := cmdHandler(t, "image.build")(c, registry.Params{"name": "reviewer", "tag": "latest", "path": src})
		if err != nil {
			t.Fatal(err)
		}
		return result.(ImageBuildResult).Digest
	}
	old := build()
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte("NEW GENERATION"), 0o600); err != nil {
		t.Fatal(err)
	}
	current := build()
	server := api.NewServer(BuildRegistry(), c).Handler()
	for _, command := range []string{"image.inspect", "image.template", "image.prompt", "image.files", "image.file", "image.provenance"} {
		t.Run(command, func(t *testing.T) {
			params := registry.Params{"ref": "reviewer:latest", "path": "manifest.json", "expected_digest": old}
			_, err := cmdHandler(t, command)(c, params)
			var userErr api.UserError
			if !errors.As(err, &userErr) || userErr.Code != "image_changed" || userErr.Status != 409 {
				t.Errorf("stale read error = %v, want image_changed 409", err)
			}
			registered, _ := testRegistry().Get(command)
			route := strings.ReplaceAll(registered.HTTP.Path, "{ref}", "reviewer%3Alatest")
			route = strings.ReplaceAll(route, "{path...}", "manifest.json")
			response := httptest.NewRecorder()
			server.ServeHTTP(response, httptest.NewRequest("GET", route+"?expected_digest="+old, nil))
			if response.Code != 409 || !strings.Contains(response.Body.String(), "image_changed") {
				t.Errorf("stale HTTP read: %d %s", response.Code, response.Body.String())
			}
			params["expected_digest"] = current
			if _, err := cmdHandler(t, command)(c, params); err != nil {
				t.Errorf("current read: %v", err)
			}
			delete(params, "expected_digest")
			if _, err := cmdHandler(t, command)(c, params); err != nil {
				t.Errorf("legacy read: %v", err)
			}
		})
	}
}

func TestImageValidateAndBuildPathAssembleExtends(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	root := t.TempDir()
	for rel, body := range map[string]string{
		"parent/Tariboyfile.yaml":     "schema_version: 2\ncapabilities: []\nskills: [{dir: ./skills/demo}]\nprompts: [{file: ./role.md}]\n",
		"parent/role.md":              "parent role",
		"parent/skills/demo/SKILL.md": "---\nname: demo\ndescription: demo\n---\nbody\n",
		"child/Tariboyfile.yaml":      "schema_version: 2\nextends: [../parent]\ncapabilities: []\nprompts: [{file: ./role.md}]\n",
		"child/role.md":               "child role",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	child := filepath.Join(root, "child")
	got, err := cmdHandler(t, "image.validate")(c, registry.Params{"path": child, "name": "child"})
	if err != nil {
		t.Fatal(err)
	}
	result := got.(ImageValidateResult)
	template := result.Template.ImagePromptTemplate
	if !result.Valid || template == nil || len(template.Entries) != 2 || template.Entries[0].Source != "./.tariboy-extends/0/role.md" || template.Entries[1].Source != "./.tariboy-extends/1/role.md" {
		t.Fatalf("validate = %#v", result)
	}
	if _, err := cmdHandler(t, "image.build")(c, registry.Params{"path": child, "name": "child"}); err != nil {
		t.Fatal(err)
	}
	manifest, err := imageStore(c).Inspect(image.Ref{Name: "child", Tag: "latest"})
	if err != nil || len(manifest.Skills) != 1 {
		t.Fatalf("manifest skills = %#v, %v", manifest.Skills, err)
	}
	checkImageBuildDirEmpty(t, c)
}

func TestImageReadsSharedSourceOnlyForMatchingDigest(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	src := writeExample(t)
	ref := image.Ref{Name: "shared", Tag: "latest"}
	parsed, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	st := imageStore(c)
	m, err := image.BuildV2(parsed, imagefile.ResolveRoots{}, ref, st, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, digest := range []string{m.Digest, "stale"} {
		data, err := json.Marshal(map[string]string{"source": src, "fingerprint": "fp", "digest": digest})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(st.Dir, ref.Name, "source.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := cmdHandler(t, "image.provenance")(c, registry.Params{"ref": ref.String()})
		if err != nil {
			t.Fatal(err)
		}
		want := digest == m.Digest
		if got := result.(ImageProvenance); got.SourceAvailable != want || (got.SourceCWD.Value == src) != want {
			t.Fatalf("provenance %+v", got)
		}
		listed, err := cmdHandler(t, "image.ls")(c, registry.Params{})
		if err != nil {
			t.Fatal(err)
		}
		if got := listed.(ImageListResult).Images[0]; (got.SourceCWD != nil) != want {
			t.Fatalf("list %+v", got)
		}
	}
}
