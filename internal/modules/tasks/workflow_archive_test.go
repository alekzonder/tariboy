package tasksmodule

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/portablearchive"
	"github.com/alekzonder/tariboy/internal/tasks"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

func workflowExport(h http.Handler, tag string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/workflow-images/flow/"+tag+"/export", nil))
	return rr
}

func badWorkflowArchive(t *testing.T, body string) []byte {
	t.Helper()
	root := t.TempDir()
	writeFlow(t, root, body)
	meta, err := json.Marshal(workflowarchive.Metadata{Name: "flow", Version: "1.0.0", Digest: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	file := portablearchive.File{Path: "Workflowfile.yaml", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Size: int64(len(body))}
	var buf bytes.Buffer
	if err := portablearchive.Write(&buf, root, portablearchive.Manifest{Format: "tariboy-portable", Version: 1, Kind: workflowarchive.Kind, Files: []portablearchive.File{file}, Metadata: meta}, []string{file.Path}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWorkflowArchives(t *testing.T) {
	t.Parallel()
	src := newWorkflowFixture(t, nil, nil)
	dst := newWorkflowFixture(t, nil, nil)
	dst.build(t)
	dst.bindQueue(t)
	writeFlow(t, src.dir, strings.Replace(flowSource, "1.0.0", "1.1.0", 1))
	built := src.build(t)
	rr := workflowExport(src.Handler, "latest")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "application/gzip" || rr.Header().Get("Content-Disposition") != `attachment; filename="tariboy-workflow-image.tar.gz"` {
		t.Fatal(rr)
	}
	var want bytes.Buffer
	if _, err := src.cfg.WorkflowImages.Export(&want, "flow", "latest"); err != nil || !bytes.Equal(want.Bytes(), rr.Body.Bytes()) {
		t.Fatal("export changed", err)
	}
	if got := workflowExport(src.Handler, "missing"); got.Code != 404 || !strings.Contains(got.Body.String(), "not_found") {
		t.Fatal(got)
	}
	if matches, err := filepath.Glob(filepath.Join(src.cfg.BaseDir, ".workflow-export-*")); err != nil || len(matches) != 0 {
		t.Fatal(matches, err)
	}
	upload := func(data []byte, size int64, status int, code string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/workflow-image-imports", bytes.NewReader(data))
		req.ContentLength = size
		out := httptest.NewRecorder()
		dst.ServeHTTP(out, req)
		var env map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &env); err != nil || out.Code != status {
			t.Fatal(err, out.Code, out.Body)
		}
		if code != "" {
			e := env["error"].(map[string]any)
			if e["code"] != code {
				t.Fatal(e)
			}
			return e
		}
		return env["result"].(map[string]any)
	}
	for _, n := range []int64{-1, (64 << 20) + 1} {
		upload(nil, n, 413, "archive_too_large")
	}
	upload([]byte("bad"), 3, 400, "bad_archive")
	bad := badWorkflowArchive(t, flowSource)
	upload(bad, int64(len(bad)), 400, "workflow_digest_mismatch")
	bad = badWorkflowArchive(t, strings.Replace(flowSource, "initial_status: work", "initial_status: bad", 1))
	e := upload(bad, int64(len(bad)), 400, "workflow_invalid")
	if len(e["details"].(map[string]any)["errors"].([]any)) == 0 {
		t.Fatal(e)
	}
	data := rr.Body.Bytes()
	for i, n := range []int64{64 << 20, int64(len(data))} {
		result := upload(data, n, 200, "")
		if result["digest"] != built["digest"] || result["created"] != (i == 0) || len(result["tags"].([]any)) != 2 {
			t.Fatal(result)
		}
	}
	q, err := dst.cfg.Control.GetQueueWorkflow(t.Context(), tasks.CustomerActor("customer"), "DEV")
	if err != nil || q.Digest != built["digest"] {
		t.Fatal(q, err)
	}
	dir := filepath.Join(dst.cfg.BaseDir, "workflow-image-imports")
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	stageErr := os.MkdirAll(dir, 0700)
	if e := upload(data, int64(len(data)), 500, "internal"); e["message"] != stageErr.Error() {
		t.Fatal(e, stageErr)
	}
	src.cfg.BaseDir = filepath.Join(src.dir, "Workflowfile.yaml")
	if out := workflowExport(src.Handler, "latest"); out.Code != 500 || !strings.Contains(out.Body.String(), "cannot stage export") {
		t.Fatal(out)
	}
}
