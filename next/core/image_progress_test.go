package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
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
}
