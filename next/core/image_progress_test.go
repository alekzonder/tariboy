package core

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestImageBuildContext(t *testing.T) {
	images := Images{store: image.Store{Dir: filepath.Join(t.TempDir(), "images")}}
	source := t.TempDir()
	manifest := filepath.Join(source, "Tariboyfile.yaml")
	if err := os.WriteFile(manifest, []byte("schema_version: 4\nprompts:\n- file: ./role.md\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := images.Build(source, "demo", nil)
	var d *diagnostickit.Diagnostic
	if !errors.As(err, &d) || d.Code != "image.prompt_not_found" || d.Details["path"] != "./role.md" {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "role.md"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := images.BuildContext(ctx, source, "demo", nil, true, func(p ImageProgress) {
		if p.Finished {
			cancel()
		}
	})
	if err != nil || ctx.Err() == nil || got.Digest == "" {
		t.Fatal(got, err)
	}
	for _, noCache := range []bool{false, true} {
		var final ImageProgress
		_, err := images.BuildContext(t.Context(), source, "demo", nil, noCache, func(p ImageProgress) {
			if p.Finished {
				final = p
			}
		})
		if err != nil || !final.Finished || final.Cached == noCache {
			t.Fatalf("noCache=%t final=%+v err=%v", noCache, final, err)
		}
	}
}

func TestImageTransfer(t *testing.T) {
	ctx := t.Context()
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	ref := srv.Listener.Addr().String() + "/roles/demo:trial"
	src := Images{store: image.Store{Dir: filepath.Join(t.TempDir(), "images")}}
	dst := Images{store: image.Store{Dir: filepath.Join(t.TempDir(), "images")}}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\ncapabilities:\n  - name: mail\n"), 0600); err != nil {
		t.Fatal(err)
	}
	built, err := src.Build(dir, "demo", []string{"latest", "dev"})
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := src.Push(ctx, "demo:dev", ref)
	if err != nil || pushed.Digest != built.Digest {
		t.Fatal(pushed, err)
	}
	local, err := src.List()
	if err != nil || len(local) != 1 || local[0].Digest != built.Digest || len(local[0].Tags) != 2 || !slices.Contains(local[0].Tags, "dev") || !slices.Contains(local[0].Tags, "latest") {
		t.Fatal(local, err)
	}
	pulled, err := dst.Pull(ctx, ref)
	if err != nil || pulled.Digest != built.Digest {
		t.Fatal(pulled, err)
	}
	got, err := dst.Inspect(ref)
	if err != nil || got.Digest != built.Digest || !slices.Equal(got.Capabilities, []string{"mail"}) {
		t.Fatal(got, err)
	}
}
