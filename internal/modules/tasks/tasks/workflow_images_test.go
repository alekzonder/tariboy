package tasks

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func workflowImageSource(t *testing.T, version string) *workflowfile.File {
	t.Helper()
	dir := t.TempDir()
	body := `schema_version: 1
name: flow
workflow_version: ` + version + `
initial_status: work
statuses:
  - id: work
    owner: customer
    transitions: [{ on: done, to: finished }]
  - { id: finished, terminal: true }
`
	if err := os.WriteFile(filepath.Join(dir, workflowfile.DefaultFilename), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := workflowfile.Parse(dir)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestOpenWorkflowImages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, actor := workflowFixture(t)
	var log bytes.Buffer
	svc.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
	images := svc.OpenWorkflowImages(ctx, t.TempDir())
	publish := func(images *WorkflowImages, version string, wantNew bool) WorkflowImageManifest {
		t.Helper()
		m, created, err := images.PublishChecked(ctx, workflowImageSource(t, version), nil)
		if err != nil || created != wantNew {
			t.Fatalf("publish %s: created=%v err=%v", version, created, err)
		}
		t.Cleanup(func() { os.Chmod(images.ContentDir(m.Name, m.Digest), 0700) })
		return m
	}
	first := publish(images, "1.0.0", true)
	if _, err := svc.SetQueueWorkflow(ctx, actor, "DEV", "flow:latest", 0); err != nil {
		t.Fatal(err)
	}
	checkBinding := func(want string, revision int64) {
		t.Helper()
		if got, err := svc.GetQueueWorkflow(ctx, actor, "DEV"); err != nil || got.Digest != want || got.Revision != revision {
			t.Fatalf("binding = %+v, %v; want %s at revision %d", got, err, want, revision)
		}
	}
	second := publish(images, "1.1.0", true)
	checkBinding(second.Digest, 2)

	other, _ := workflowFixture(t)
	from := other.OpenWorkflowImages(ctx, t.TempDir())
	third := publish(from, "1.2.0", true)
	var archive bytes.Buffer
	if _, err := from.Export(&archive, third.Name, "latest"); err != nil {
		t.Fatal(err)
	}
	if m, created, err := images.Import(ctx, &archive, int64(archive.Len()), t.TempDir()); err != nil || !created || m.Digest != third.Digest {
		t.Fatalf("import = %s, %v, %v", m.Digest, created, err)
	}
	t.Cleanup(func() { os.Chmod(images.ContentDir(third.Name, third.Digest), 0700) })
	checkBinding(third.Digest, 3)

	if _, err := svc.db.Exec(`CREATE TRIGGER refuse_follow BEFORE UPDATE ON task_queue_workflows
		BEGIN SELECT RAISE(ABORT, 'follow refused'); END`); err != nil {
		t.Fatal(err)
	}
	fourth := publish(images, "1.3.0", true)
	checkBinding(third.Digest, 3)
	if !strings.Contains(log.String(), "follow queue workflows") || !strings.Contains(log.String(), "follow refused") {
		t.Fatalf("missing warning: %s", log.String())
	}
	if _, err := svc.db.Exec("DROP TRIGGER refuse_follow"); err != nil {
		t.Fatal(err)
	}
	publish(images, "1.3.0", false)
	checkBinding(fourth.Digest, 4)

	if _, err := svc.SetQueueWorkflow(ctx, actor, "DEV", "flow:"+first.Digest, 4); err != nil {
		t.Fatal(err)
	}
	publish(images, "1.4.0", true)
	checkBinding(first.Digest, 5)
}
