package stores

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const archivePayload = "runnable bytes"

type archiveCore struct {
	truncated           bool
	closes, validations int
	targets             []string
	installErr          error
}

type archiveStream struct {
	io.Reader
	core *archiveCore
}

func (s archiveStream) Close() error {
	s.core.closes++
	return nil
}

func (c *archiveCore) OpenImageArtifact(_ context.Context, ref string) (modproto.ImageArtifact, io.ReadCloser, error) {
	if ref != "demo:latest" {
		return modproto.ImageArtifact{}, nil, errors.New("unknown image " + ref)
	}
	a := modproto.ImageArtifact{
		Ref: ref, Digest: "image-digest", Size: int64(len(archivePayload)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(archivePayload))), Capabilities: []string{},
	}
	data := archivePayload
	if c.truncated {
		data = data[:3]
	}
	return a, archiveStream{strings.NewReader(data), c}, nil
}

func checkArchiveBytes(r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil || string(b) != archivePayload {
		return fmt.Errorf("invalid artifact %q (%v)", b, err)
	}
	return nil
}

func (c *archiveCore) ValidateImageArtifact(_ context.Context, _ modproto.ImageArtifact, r io.Reader) error {
	c.validations++
	return checkArchiveBytes(r)
}

func (c *archiveCore) InstallImageArtifact(_ context.Context, a modproto.ImageArtifact, target string, r io.Reader) (modproto.ImageInstallResult, error) {
	c.targets = append(c.targets, target)
	if err := checkArchiveBytes(r); err != nil {
		return modproto.ImageInstallResult{}, err
	}
	if target == "" {
		return modproto.ImageInstallResult{Ref: a.Ref, Digest: a.Digest, Reused: true}, c.installErr
	}
	return modproto.ImageInstallResult{Ref: target, Digest: a.Digest}, c.installErr
}

func archiveMux(dir string, core *archiveCore) *http.ServeMux {
	mux := http.NewServeMux()
	registerArchiveRoutes(mux, newArchiveHandler(dir, core).ServeHTTP)
	return mux
}

func archiveRequest(h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, body))
	return w
}

func archiveResult[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var response struct {
		OK     bool
		Result T
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.OK {
		t.Fatalf("unexpected archive response %d %s", w.Code, w.Body)
	}
	return response.Result
}

func checkArchiveError(t *testing.T, w *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	var response struct {
		OK    *bool
		Error struct{ Code, Message string }
	}
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.OK == nil || *response.OK ||
		response.Error.Code != code || response.Error.Message == "" || message != "" && response.Error.Message != message {
		t.Fatalf("want %d %s %q, got %d %s", status, code, message, w.Code, w.Body)
	}
}

func checkArchiveStaging(t *testing.T, dir string, ids ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "image-imports" {
		t.Fatalf("workdir = %v, %v", entries, err)
	}
	entries, err = os.ReadDir(filepath.Join(dir, "image-imports"))
	if err != nil || len(entries) != len(ids) {
		t.Fatalf("staging = %v, %v, want %v", entries, err, ids)
	}
	for i, entry := range entries {
		if entry.Name() != ids[i] || !entry.IsDir() {
			t.Fatalf("staging = %v, want %v", entries, ids)
		}
	}
}

func TestArchiveRoutes(t *testing.T) {
	want := []modproto.Route{
		{Method: "GET", Path: "/api/images/{ref}/export"},
		{Method: "POST", Path: "/api/image-imports"},
		{Method: "POST", Path: "/api/image-imports/{id}/apply"},
	}
	if got := archiveRoutes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("routes = %+v, want %+v", got, want)
	}
}

func TestArchiveApplyAfterRestart(t *testing.T) {
	dir, core := t.TempDir(), new(archiveCore)
	h := archiveMux(dir, core)
	export := archiveRequest(h, "GET", "/api/images/demo:latest/export", nil)
	if export.Code != 200 || export.Header().Get("Content-Type") != "application/gzip" ||
		export.Header().Get("Content-Disposition") != `attachment; filename="tariboy-image.tar.gz"` || core.closes != 1 {
		t.Fatalf("export = %d %v, stream closes = %d", export.Code, export.Header(), core.closes)
	}
	checkArchiveStaging(t, dir)
	for _, tc := range []struct {
		body, ref string
		reused    bool
	}{
		{`{"ref":"copy:stable"}`, "copy:stable", false},
		{"", "demo:latest", true},
	} {
		w := archiveRequest(h, "POST", "/api/image-imports", bytes.NewReader(export.Body.Bytes()))
		p := archiveResult[imageportable.Preview](t, w)
		if p.ImportID == "" || p.Ref != "demo:latest" || p.Digest != "image-digest" {
			t.Fatalf("preview = %+v", p)
		}
		checkArchiveStaging(t, dir, p.ImportID)
		h = archiveMux(dir, core)
		path := "/api/image-imports/" + p.ImportID + "/apply"
		got := archiveResult[modproto.ImageInstallResult](t, archiveRequest(h, "POST", path, strings.NewReader(tc.body)))
		if got.Ref != tc.ref || got.Digest != p.Digest || got.Reused != tc.reused {
			t.Fatalf("apply = %+v", got)
		}
		checkArchiveStaging(t, dir)
		checkArchiveError(t, archiveRequest(h, "POST", path, nil), 409, "image_import_failed", "image portable: import preview not found")
	}
	if core.validations != 2 || !reflect.DeepEqual(core.targets, []string{"copy:stable", ""}) {
		t.Fatalf("validations = %d, installs = %q", core.validations, core.targets)
	}
}

func TestArchiveApplyInvalidBodyAndLostResponse(t *testing.T) {
	dir := t.TempDir()
	core := &archiveCore{installErr: modkit.ErrImageInstallUnknown}
	h := archiveMux(dir, core)
	export := archiveRequest(h, "GET", "/api/images/demo:latest/export", nil)
	p := archiveResult[imageportable.Preview](t, archiveRequest(h, "POST", "/api/image-imports", export.Body))
	path := "/api/image-imports/" + p.ImportID + "/apply"
	for _, body := range []string{"{", `{"ref":"` + strings.Repeat("x", 1<<20) + `"}`} {
		w := archiveRequest(h, "POST", path, strings.NewReader(body))
		checkArchiveError(t, w, 400, "bad_json", "request body is not valid JSON")
	}
	checkArchiveError(t, archiveRequest(h, "POST", path, nil), 409, "image_import_failed", modkit.ErrImageInstallUnknown.Error())
	checkArchiveStaging(t, dir, p.ImportID)
	if len(core.targets) != 1 {
		t.Fatalf("installation requested %d times", len(core.targets))
	}
}

func TestArchivePreviewRejectsInvalidUploads(t *testing.T) {
	dir, core := t.TempDir(), new(archiveCore)
	h := archiveMux(dir, core)
	for _, length := range []int64{-1, (64 << 20) + 1} {
		r := httptest.NewRequest("POST", "/api/image-imports", nil)
		r.ContentLength = length
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		checkArchiveError(t, w, 413, "archive_too_large", "image archive size is missing or exceeds 64 MiB")
	}
	export := archiveRequest(h, "GET", "/api/images/demo:latest/export", nil)
	raw := export.Body.Bytes()
	for _, body := range [][]byte{raw[:len(raw)/2], []byte("not an archive")} {
		checkArchiveError(t, archiveRequest(h, "POST", "/api/image-imports", bytes.NewReader(body)), 400, "bad_archive", "")
		checkArchiveStaging(t, dir)
	}
	if core.validations != 0 {
		t.Fatalf("invalid uploads reached core %d times", core.validations)
	}
}

type interruptedArchiveWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *interruptedArchiveWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, io.ErrClosedPipe
}

func TestArchiveExportFailureCleanup(t *testing.T) {
	dir, core := t.TempDir(), new(archiveCore)
	h := archiveMux(dir, core)
	w := archiveRequest(h, "GET", "/api/images/missing/export", nil)
	checkArchiveError(t, w, 404, "image_not_exportable", "unknown image missing")
	checkArchiveStaging(t, dir)
	core.truncated = true
	w = archiveRequest(h, "GET", "/api/images/demo:latest/export", nil)
	checkArchiveError(t, w, 404, "image_not_exportable", "image portable: artifact stream mismatch")
	checkArchiveStaging(t, dir)
	core.truncated = false
	broken := &interruptedArchiveWriter{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(broken, httptest.NewRequest("GET", "/api/images/demo:latest/export", nil))
	if broken.writes != 1 || core.closes != 2 {
		t.Fatalf("writes = %d, stream closes = %d", broken.writes, core.closes)
	}
	checkArchiveStaging(t, dir)
}

func TestArchivePreviewCancellationUnblocksRead(t *testing.T) {
	dir := t.TempDir()
	h := archiveMux(dir, new(archiveCore))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/image-imports", reader)
	r.ContentLength = 100
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer reader.Close()
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	if _, err := writer.Write([]byte{0x1f}); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
		checkArchiveStaging(t, dir)
	case <-time.After(3 * time.Second):
		t.Fatal("canceled preview still reading upload")
	}
}
