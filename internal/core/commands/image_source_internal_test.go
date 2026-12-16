package commands

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/imagesource"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/image"
)

func TestImageSourceValidateAcceptsNewV2Source(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	if _, err := imageSourceStore(c).Create(imagesource.CreateRequest{Name: "reviewer", Prompt: "Review the task."}); err != nil {
		t.Fatal(err)
	}

	result, err := registry.Call(c, context.Background(), imageSourceValidate(), registry.Params{"name": "reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	response := result.(ImageSourceValidateResult)
	if !response.Valid || response.Diagnostics == nil || len(response.Diagnostics) != 0 {
		t.Fatalf("validation response = %#v", response)
	}
}

func TestImageSourceBuildCopiesGitProvenanceIntoSnapshot(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	want := imagesource.Provenance{
		RepositoryID: "production-agent-images",
		GitCommit:    "91ab820",
		LockDigest:   "sha256:lock",
	}
	if _, err := imageSourceStore(c).Create(imagesource.CreateRequest{
		Name: "reviewer", Prompt: "Review the task.", Provenance: want,
	}); err != nil {
		t.Fatal(err)
	}

	result, err := registry.Call(c, context.Background(), imageSourceBuild(), registry.Params{"name": "reviewer", "tag": "v7"})
	if err != nil {
		t.Fatal(err)
	}
	digest := result.(ImageSourceBuildResult).Digest
	snapshot, ok, err := imageSnapshotStore(c).LookupDigest(context.Background(), digest)
	if err != nil || !ok {
		t.Fatalf("LookupDigest = ok %v, err %v", ok, err)
	}
	if snapshot.RepositoryID != want.RepositoryID || snapshot.GitCommit != want.GitCommit || snapshot.LockDigest != want.LockDigest {
		t.Fatalf("snapshot provenance = %+v, want %+v", snapshot, want)
	}
}

func TestImageSourceBuildWaitsForItsNameLock(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	if _, err := imageSourceStore(c).Create(imagesource.CreateRequest{Name: "reviewer", Prompt: "Review the task."}); err != nil {
		t.Fatal(err)
	}
	entered, release, locked := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		locked <- image.WithRefLock("reviewer", func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	done := make(chan error, 1)
	go func() {
		_, err := registry.Call(c, context.Background(), imageSourceBuild(), registry.Params{"name": "reviewer", "tag": "v1"})
		done <- err
	}()
	select {
	case err := <-done:
		close(release)
		<-locked
		t.Fatalf("editable-source publisher ignored its image name lock: %v", err)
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

func TestImageSourceBuildRejectsDisabledExternalCapability(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	installDisabledModule(t, c, "widget")
	if _, err := imageSourceStore(c).Create(imagesource.CreateRequest{Name: "reviewer", Prompt: "Review the task."}); err != nil {
		t.Fatal(err)
	}
	yaml := "schema_version: 2\ncapabilities:\n  - name: widget\n"
	if err := os.WriteFile(filepath.Join(c.BaseDir, "image-sources", "reviewer", "Tariboyfile.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := registry.Call(c, context.Background(), imageSourceBuild(), registry.Params{"name": "reviewer", "tag": "v1"}); err == nil || !strings.Contains(err.Error(), `unknown capability "widget"`) {
		t.Fatalf("image source build error = %v", err)
	}
}

func TestImageSourceBuildRefusesConflictingImageVersion(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	sources := imageSourceStore(c)
	if _, err := sources.Create(imagesource.CreateRequest{Name: "reviewer", Prompt: "Review the task."}); err != nil {
		t.Fatal(err)
	}
	if err := sources.WriteFile("reviewer", "Tariboyfile.yaml", []byte("schema_version: 2\nimage_version: 1.0.0\nprompts:\n  - file: ./PROMPT.md\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Call(c, context.Background(), imageSourceBuild(), registry.Params{"name": "reviewer"}); err != nil {
		t.Fatal(err)
	}
	if err := sources.WriteFile("reviewer", "PROMPT.md", []byte("Review the task twice.")); err != nil {
		t.Fatal(err)
	}
	_, err := registry.Call(c, context.Background(), imageSourceBuild(), registry.Params{"name": "reviewer"})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "image_version_conflict" || ue.Status != http.StatusConflict {
		t.Fatalf("err = %#v, want image_version_conflict with status 409", err)
	}
}
