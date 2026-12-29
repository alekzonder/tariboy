package transport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
)

func TestAttachmentContract(t *testing.T) {
	doc, err := CoreDocument()
	check(t, err)
	for _, field := range []struct{ method, name string }{
		{"core.thread.send", "attachment_batch_id"},
		{"core.thread.fork", "attachment_batch_id"},
		{"core.iteration.start", "attachment_batch_id"},
		{"core.iteration.start", "new_thread"},
	} {
		found := false
		for _, m := range doc.Methods {
			if m.Name == field.method {
				for _, p := range m.Params {
					if p.Name == field.name && !p.Required {
						found = true
					}
				}
			}
		}
		if !found {
			t.Errorf("%s missing optional %s", field.method, field.name)
		}
	}
}

func attachmentRequest(t *testing.T, metadata string, files ...string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	check(t, writer.WriteField("metadata", metadata))
	for _, data := range files {
		part, err := writer.CreateFormFile("file", "unused.bin")
		check(t, err)
		_, err = part.Write([]byte(data))
		check(t, err)
	}
	check(t, writer.Close())
	q := httptest.NewRequest("POST", "http://localhost/thread-attachments", &body)
	q.Header.Set("Content-Type", writer.FormDataContentType())
	q.RemoteAddr = "127.0.0.1:1234"
	return q
}

func TestAttachmentUpload(t *testing.T) {
	app, err := api.New(nil, api.Identity{}, nil)
	check(t, err)
	s, err := New(&core.Runtime{}, app.Registry, nil, Access{Kind: Local, InstallationID: "test", AllowedOrigins: []string{"http://localhost:3000"}}, nil)
	check(t, err)
	defer s.Close()
	for _, tc := range []struct {
		meta string
		code int
	}{
		{"{}", 400},
		{`{"installation_id":"wrong","principal_id":"local","thread_id":"agent/a","cwd":"","files":[{"name":"f","size":1}]}`, 409},
		{`{"installation_id":"wrong","principal_id":"local","thread_id":"id","cwd":"","files":[{"name":"f","size":1}]}`, 400},
		{"{", 400},
		{strings.Repeat("x", 8193), 413},
		{`{"installation_id":"wrong","principal_id":"local","thread_id":"id","cwd":"/work","files":[{"name":"f","size":1}]}`, 409},
		{`{"installation_id":"test","principal_id":"other","thread_id":"id","cwd":"/work","files":[{"name":"f","size":1}]}`, 403},
	} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, attachmentRequest(t, tc.meta, "x"))
		if w.Code != tc.code || !json.Valid(w.Body.Bytes()) || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("status %d, want %d, response %s", w.Code, tc.code, w.Body)
		}
	}
	q := attachmentRequest(t, "{}", "x")
	body, err := io.ReadAll(q.Body)
	check(t, err)
	q.Body = io.NopCloser(bytes.NewReader(bytes.Replace(body, []byte("Content-Disposition"), []byte("X-Long: "+strings.Repeat("x", 8192)+"\r\nContent-Disposition"), 1)))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, q)
	if w.Code != 413 {
		t.Errorf("oversized part header: %d", w.Code)
	}
	for _, route := range []string{"/thread-attachments", "/thread-attachments/info"} {
		for origin, want := range map[string]int{"http://localhost:3000": 204, "http://localhost:4000": 403} {
			q := httptest.NewRequest("OPTIONS", "http://localhost"+route, nil)
			q.RemoteAddr = "127.0.0.1:1234"
			q.Header.Set("Origin", origin)
			q.Header.Set("Access-Control-Request-Method", "POST")
			q.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, q)
			if w.Code != want {
				t.Errorf("%s %s got %d want %d", route, origin, w.Code, want)
			}
		}
	}
}

type revokeReader struct {
	io.Reader
	revoke func()
}

func (r *revokeReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if r.revoke != nil {
		r.revoke()
		r.revoke = nil
	}
	return n, err
}

func TestAttachmentUploadAndInfo(t *testing.T) {
	ctx := t.Context()
	bin, err := filepath.Abs("../../../core/internal/testdata")
	check(t, err)
	base := t.TempDir()
	runtime, err := core.Open(core.Options{
		BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "/bin/false", MailBin: "/bin/false",
		Environment: []string{"PATH=" + bin + ":/bin:/usr/bin", "HOME=" + t.TempDir(), "TARIBOY_SHELL_ENV=1"},
	})
	check(t, err)
	defer runtime.Close()
	check(t, runtime.Start(ctx))
	th, err := runtime.Threads.Create(ctx, core.ThreadConfig{Harness: "opencode", PermissionMode: "default", CWD: t.TempDir()})
	check(t, err)
	app, err := api.New(runtime, api.Identity{}, nil)
	check(t, err)
	server, err := New(runtime, app.Registry, nil, Access{Kind: Local, InstallationID: "test"}, nil)
	check(t, err)
	defer server.Close()
	data := strings.Repeat("a", 1<<20+1)
	metadata := fmt.Sprintf(`{"thread_id":%q,"cwd":%q,"installation_id":"test","principal_id":"local","files":[{"name":"test.bin","size":%d}]}`, th.ID, th.CWD, len(data))
	for _, file := range []string{`{"name":"f"}`, `{"name":"f","size":null}`, `{"name":"f","size":0,"path":""}`} {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, attachmentRequest(t, metadata[:strings.Index(metadata, "[")+1]+file+"]}", ""))
		if w.Code != 400 {
			t.Errorf("accepted invalid file metadata %s: %d", file, w.Code)
		}
	}
	token := filepath.Join(t.TempDir(), "token")
	check(t, os.WriteFile(token, []byte("original"), 0600))
	legacyApp, err := api.New(runtime, api.Identity{}, nil)
	check(t, err)
	legacy, err := New(runtime, legacyApp.Registry, nil, Access{Kind: Legacy, InstallationID: "test", TokenFile: token}, nil)
	check(t, err)
	defer legacy.Close()
	upload := attachmentRequest(t, strings.Replace(metadata, `"local"`, `"legacy"`, 1), data)
	upload.Header.Set("Authorization", "Bearer original")
	upload.Body = io.NopCloser(&revokeReader{upload.Body, func() { check(t, os.WriteFile(token, []byte("rotated"), 0600)) }})
	denied := httptest.NewRecorder()
	legacy.ServeHTTP(denied, upload)
	if denied.Code != 403 {
		t.Errorf("revoked upload: %d %s", denied.Code, denied.Body)
	}
	entries, err := os.ReadDir(filepath.Join(base, "attachments"))
	check(t, err)
	if len(entries) != 0 {
		t.Fatal("failed upload left files behind")
	}
	for _, files := range [][]string{nil, {"x"}, {data, "extra"}} {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, attachmentRequest(t, metadata, files...))
		if w.Code != 400 {
			t.Fatalf("invalid parts: %d %s", w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, attachmentRequest(t, metadata, data))
	var batch core.AttachmentBatch
	check(t, json.Unmarshal(w.Body.Bytes(), &batch))
	if w.Code != 200 || len(batch.Files) != 1 {
		t.Fatalf("%d: %s", w.Code, w.Body)
	}
	got, err := os.ReadFile(batch.Files[0].Path)
	check(t, err)
	if string(got) != data {
		t.Fatal("wrong content")
	}
	info := fmt.Sprintf(`{"thread_id":%q,"batch_ids":[%q]}`, th.ID, batch.BatchID)
	req := httptest.NewRequest("POST", "http://localhost/thread-attachments/info", strings.NewReader(info))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.ServeHTTP(w, req)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"batches":[]}` {
		t.Fatalf("unclaimed metadata exposed: %d %s", w.Code, w.Body)
	}
}
