package stores

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

func newTestCatalog(t *testing.T) *stores.Catalog {
	t.Helper()
	workdir := t.TempDir()
	db, err := catalogdb.OpenDB(workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return stores.New(db, workdir, nil)
}

func TestCatalogEmptyAndFailedReads(t *testing.T) {
	t.Parallel()
	c := newTestCatalog(t)
	for _, setup := range []bool{false, true} {
		result, err := catalogRead(t.Context(), c, storeproto.CatalogReadRequest{Setup: setup})
		if err != nil || result.Registrations == nil || len(result.Registrations) != 0 {
			t.Errorf("empty catalog (setup=%t) = %+v, %v", setup, result, err)
		}
	}
	if err := c.DB.Close(); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []bool{false, true} {
		_, err := catalogRead(t.Context(), c, storeproto.CatalogReadRequest{Setup: setup})
		if e, ok := errors.AsType[modkit.Error](err); !ok || e.Status != 500 || e.Code != "internal" || e.Msg != "internal error" {
			t.Errorf("closed catalog (setup=%t) = %v", setup, err)
		}
	}
}

// Sequential because the test sets GIT_TRACE and holds the shared catalog lock.
func TestCatalogReadModes(t *testing.T) {
	c := newTestCatalog(t)
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	sourceFile(t, filepath.Join(root, "workflows/demo/Workflowfile.yaml"), "version: 1\n")
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-qm", "test"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	for _, name := range []string{"z", "a"} {
		got, err := catalogAdd(t.Context(), c, storeproto.CatalogAddRequest{Name: name, Source: root})
		if err != nil || got.Name != name || got.Source != root || got.Path != root || got.Commit == "" || got.Ref != "" {
			t.Fatalf("add %s = %+v, %v", name, got, err)
		}
	}
	trace := filepath.Join(t.TempDir(), "setup")
	t.Setenv("GIT_TRACE", trace)
	want := []storeproto.RegistrationSource{{Name: "a", Source: root}, {Name: "z", Source: root}}
	setup, err := catalogRead(t.Context(), c, storeproto.CatalogReadRequest{Setup: true})
	if err != nil || !slices.Equal(setup.Registrations, want) {
		t.Fatalf("setup = %+v, %v", setup, err)
	}
	if data, err := os.ReadFile(trace); err != nil || strings.Count(string(data), "rev-parse HEAD") != 2 {
		t.Fatalf("setup Git trace = %s, %v", data, err)
	}

	_, release, err := c.PrepareWorkflowBuildContext(t.Context(), "a/demo", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	t.Setenv("GIT_TRACE", trace+"-held")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	status, err := catalogRead(ctx, c, storeproto.CatalogReadRequest{Setup: false})
	if err != nil {
		t.Fatalf("status during build: %v", err)
	}
	if len(status.Registrations) != 2 || !slices.Contains(status.Registrations, want[0]) || !slices.Contains(status.Registrations, want[1]) {
		t.Errorf("status = %+v", status)
	}
	checkSetupCancellation(t, c)
	if data, err := os.ReadFile(trace + "-held"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected Git trace while source held = %s, %v", data, err)
	}
}

func checkSetupCancellation(t *testing.T, c *stores.Catalog) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := catalogRead(ctx, c, storeproto.CatalogReadRequest{Setup: true})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || ctx.Err() == nil {
			t.Fatalf("setup did not wait for cancellation (err=%v, ctx=%v)", err, ctx.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled setup still blocked on held source")
	}
}

func TestCatalogAddErrors(t *testing.T) {
	t.Parallel()
	c := newTestCatalog(t)
	source := t.TempDir()
	if _, err := catalogAdd(t.Context(), c, storeproto.CatalogAddRequest{Name: "used", Source: source}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body      string
		status    int
		code, msg string
	}{
		{`{"name":"used","source":"/src","ref":""}`, 409, "store_exists", "Store already exists: used"},
		{`{"name":"","source":"/src","ref":""}`, 400, "bad_store", `invalid Store name ""`},
		{`{"name":"new","source":"","ref":""}`, 400, "bad_store", "invalid Store source"},
		{`{"name":"new","source":"/src","ref":".."}`, 400, "bad_store_ref", `invalid Store ref ".."`},
	} {
		var req storeproto.CatalogAddRequest
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatalf("valid wire request rejected: %v", err)
		}
		got, err := catalogAdd(t.Context(), c, req)
		e, ok := errors.AsType[modkit.Error](err)
		if !ok || e.Status != tc.status || e.Code != tc.code || e.Msg != tc.msg || got != (storeproto.Registration{}) {
			t.Errorf("add %s = %+v, %#v", tc.body, got, err)
		}
	}
	rows, err := c.Registrations(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Name != "used" || rows[0].Source != source {
		t.Errorf("registrations after failed adds = %+v, %v", rows, err)
	}
}
