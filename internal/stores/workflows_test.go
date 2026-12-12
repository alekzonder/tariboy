package stores

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

func writeWorkflow(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, "workflows", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDetailListsWorkflowSources(t *testing.T) {
	base, source := t.TempDir(), t.TempDir()
	catalog, db := openCatalog(t, base)
	defer db.Close()
	writeWorkflow(t, source, "a", "schema_version: 1\nname: a\nworkflow_version: 1.2.3\n")
	writeWorkflow(t, source, "b", "schema_version: 1\nbogus: true\n")
	if _, err := catalog.Add(context.Background(), "team", source, ""); err != nil {
		t.Fatal(err)
	}
	detail, err := catalog.Detail(context.Background(), "team")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Workflows) != 2 {
		t.Fatalf("workflows = %#v", detail.Workflows)
	}
	if got := detail.Workflows[0]; got.Name != "a" || got.Version != "1.2.3" || got.Error != "" {
		t.Fatalf("a = %#v", got)
	}
	if got := detail.Workflows[1]; got.Name != "b" || got.Version != "" || got.Error == "" {
		t.Fatalf("b = %#v", got)
	}
}

func TestDetailWithoutWorkflowsDirectoryHasEmptyList(t *testing.T) {
	base, source := t.TempDir(), t.TempDir()
	catalog, db := openCatalog(t, base)
	defer db.Close()
	if _, err := catalog.Add(context.Background(), "team", source, ""); err != nil {
		t.Fatal(err)
	}
	detail, err := catalog.Detail(context.Background(), "team")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Workflows == nil || len(detail.Workflows) != 0 {
		t.Fatalf("workflows = %#v", detail.Workflows)
	}
	raw, _ := json.Marshal(detail)
	if !strings.Contains(string(raw), `"workflows":[]`) {
		t.Fatalf("json = %s", raw)
	}
}

func TestPrepareWorkflowBuild(t *testing.T) {
	base, source := t.TempDir(), t.TempDir()
	catalog, db := openCatalog(t, base)
	defer db.Close()
	dir := writeWorkflow(t, source, "a", "schema_version: 1\n")
	if _, err := catalog.Add(context.Background(), "team", source, ""); err != nil {
		t.Fatal(err)
	}
	prepared, release, err := catalog.PrepareWorkflowBuildContext(t.Context(), "team/a", 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if want := (PreparedBuild{Name: "a", Path: dir}); !reflect.DeepEqual(prepared, want) {
		t.Fatalf("prepared = %#v, want %#v", prepared, want)
	}
	for _, bad := range []string{"x/../y", "team", "team/a/b", "team/missing"} {
		if _, unlock, err := catalog.PrepareWorkflowBuildContext(t.Context(), bad, 0); err == nil || unlock != nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
	if _, _, err := catalog.PrepareWorkflowBuildContext(t.Context(), "x/../y", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	// The failed calls must have released the lock.
	if _, err := catalog.Detail(context.Background(), "team"); err != nil {
		t.Fatal(err)
	}
}

// Sequential because all catalogs share one lock.
func TestPrepareWorkflowBuildContext(t *testing.T) {
	c, db := openCatalog(t, t.TempDir())
	defer db.Close()
	root := t.TempDir()
	writeWorkflow(t, root, "a", "")
	if _, err := c.Add(t.Context(), "team", root, ""); err != nil {
		t.Fatal(err)
	}
	_, release, err := c.PrepareWorkflowBuildContext(t.Context(), "team/a", 0)
	if err != nil {
		t.Fatal(err)
	}
	refresh := make(chan error, 1)
	go func() { _, err := c.Refresh(t.Context(), "team"); refresh <- err }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, unlock, err := c.PrepareWorkflowBuildContext(ctx, "team/a", time.Second); !errors.Is(err, context.DeadlineExceeded) || unlock != nil {
		t.Errorf("canceled wait = %v, release %t", err, unlock != nil)
	}
	if _, unlock, err := c.PrepareWorkflowBuildContext(t.Context(), "team/a", time.Millisecond); !errors.Is(err, ErrCatalogBusy) || unlock != nil {
		t.Errorf("expired wait = %v, release %t", err, unlock != nil)
	}
	select {
	case err := <-refresh:
		release()
		t.Fatalf("refresh ran during lease: %v", err)
	default:
	}
	release()
	select {
	case err := <-refresh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("refresh blocked")
	}
	_, release, err = c.PrepareWorkflowBuildContext(t.Context(), "team/a", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	release()

	c.DB.SetMaxOpenConns(1)
	conn, err := c.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := c.DB.Stats().WaitCount
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, unlock, err := c.PrepareWorkflowBuildContext(ctx, "team/a", time.Millisecond)
		if unlock != nil {
			unlock()
			err = errors.New("unexpected release")
		}
		done <- err
	}()
	if !testutil.WaitFor(time.Second, func() bool { return c.DB.Stats().WaitCount > waits }) {
		t.Fatal("not waiting for DB")
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("DB wait: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("DB wait ignored cancellation")
	}
}
