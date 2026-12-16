package catalogdb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func openDatabase(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := OpenDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

type publishedImage struct{}

func (publishedImage) LatestImages(context.Context, modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	return modproto.LatestImagesResponse{Rows: []modproto.LatestImage{{Name: "demo", Status: "built", Version: "1.0.0"}}}, nil
}

func TestCatalogDatabaseRestart(t *testing.T) {
	t.Parallel()
	workdir, source := t.TempDir(), t.TempDir()
	dir := filepath.Join(source, "images", "demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := "schema_version: 2\nimage_version: 2.0.0\ncapabilities: []\nprompts: []\n"
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	db := openDatabase(t, workdir)
	catalog := stores.New(db, workdir, publishedImage{})
	if rows, err := catalog.List(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("new catalog = %+v, %v", rows, err)
	}
	if _, err := catalog.Add(t.Context(), "local", source, ""); err != nil {
		t.Fatal(err)
	}
	var defaults bool
	err := db.QueryRow(`SELECT auto_interval_minutes=0 AND auto_images='' AND auto_last_run_at=0
		AND auto_results='[]' AND ref='' FROM image_stores`).Scan(&defaults)
	if err != nil || !defaults {
		t.Fatalf("unexpected defaults, err = %v", err)
	}
	start := time.Unix(1700000000, 0)
	catalog.Now = func() time.Time { return start }
	if _, err := catalog.SetAuto(t.Context(), "local", 5, []string{"demo"}); err != nil {
		t.Fatal(err)
	}
	at := start.Add(5 * time.Minute)
	catalog.RunAutoCycle(t.Context(), at, func(context.Context, string) error { return errors.New("build failed") }, nil)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = openDatabase(t, workdir)
	got, err := stores.New(db, workdir, publishedImage{}).Detail(t.Context(), "local")
	if err != nil {
		t.Fatal(err)
	}
	want := stores.AutoBuild{IntervalMinutes: 5, Images: []string{"demo"}, Results: []stores.AutoResult{{
		Image: "demo", Selector: "local/demo", At: modkit.FormatTime(at), ImageVersion: "2.0.0", Error: "build failed",
	}}}
	if got.Name != "local" || got.Source != source || got.Path != source || got.Ref != "" || !reflect.DeepEqual(got.Auto, want) {
		t.Fatalf("reopened catalog = %+v, want local source %s and %+v", got, source, want)
	}
	var lastRun int64
	if err := db.QueryRow("SELECT auto_last_run_at FROM image_stores WHERE name='local'").Scan(&lastRun); err != nil || lastRun != at.Unix() {
		t.Fatalf("last run = %d, %v, want %d", lastRun, err, at.Unix())
	}
}

func TestCatalogSnapshot(t *testing.T) {
	t.Parallel()
	workdir, source, dir := t.TempDir(), t.TempDir(), t.TempDir()
	db := openDatabase(t, workdir)
	if _, err := stores.New(db, workdir, nil).Add(t.Context(), "local", source, ""); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{source, filepath.Join(workdir, "stores", "team"), filepath.Join(workdir, "image-imports"), filepath.Join(workdir, "image-build")} {
		if err := os.MkdirAll(base, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "private"), []byte("omit"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	body, err := json.Marshal(modproto.SnapshotRequest{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	target, err := modkit.SnapshotDir(body)
	if err != nil || target != dir {
		t.Fatalf("snapshot directory = %q, %v", target, err)
	}
	result, err := modkit.SnapshotDB(t.Context(), db, target, DatabaseName)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "stores.db")
	got, err := json.Marshal(result)
	want, _ := json.Marshal(map[string]string{"path": path})
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("snapshot response = %s, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "stores.db" {
		t.Fatalf("snapshot contents = %v, %v", entries, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0600 {
		t.Fatalf("snapshot file = %v, %v", info, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = modkit.SnapshotDB(t.Context(), db, dir, DatabaseName)
	checkBadRequest(t, err, "snapshot directory must be empty")
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("existing snapshot changed, err = %v", err)
	}
	rows, err := stores.New(openDatabase(t, dir), dir, nil).Registrations(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Name != "local" || rows[0].Source != source {
		t.Fatalf("snapshot rows = %+v, %v", rows, err)
	}
}

func checkBadRequest(t *testing.T, err error, message string) {
	t.Helper()
	var public modkit.Error
	if !errors.As(err, &public) || public.Code != "bad_request" || public.Msg != message {
		t.Fatalf("expected bad_request %q, got %v", message, err)
	}
}

func TestCatalogSnapshotFailure(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{`, `{}`, `{"dir":"relative"}`} {
		_, err := modkit.SnapshotDir(json.RawMessage(body))
		checkBadRequest(t, err, "snapshot directory must be absolute")
	}
	db := openDatabase(t, t.TempDir())
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := modkit.SnapshotDB(ctx, db, dir, DatabaseName); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled snapshot = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := modkit.SnapshotDB(t.Context(), db, dir, DatabaseName); err == nil {
		t.Fatal("snapshot of closed database succeeded")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("partial snapshot left behind = %v, %v", entries, err)
	}
}
