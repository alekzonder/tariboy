package stores

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type sourceFixture struct {
	server              *httptest.Server
	root, trace, commit string
}

func sourceFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func serveSources(t *testing.T, beforeFetch string) sourceFixture {
	t.Helper()
	catalog := newTestCatalog(t)
	root, base := t.TempDir(), catalog.BaseDir
	trace := filepath.Join(testutil.SkillGit(t, beforeFetch), "trace")
	sourceFile(t, filepath.Join(root, "skills-lock.json"), testutil.GitHubSkillLock)
	const image = "schema_version: 2\ncapabilities: []\nprompts: []\n"
	sourceFile(t, filepath.Join(root, "images/base/Tariboyfile.yaml"), image)
	demo := filepath.Join(root, "images/demo/Tariboyfile.yaml")
	sourceFile(t, demo, image+"extends: [../base]\n")
	sourceFile(t, filepath.Join(root, "images/broken/Tariboyfile.yaml"), "schema_version: nope\n")
	sourceFile(t, filepath.Join(root, "workflows/demo/Workflowfile.yaml"), "version: 1\n")
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "test"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	sourceFile(t, demo, image)
	reg, err := catalog.Add(t.Context(), "team", root, "")
	if err != nil {
		t.Fatal(err)
	}
	module := modkit.Module{Routes: SourceRoutes(catalog, filepath.Join(base, "modules"))}
	server := httptest.NewServer(module.Handler())
	server.Client().Timeout = 20 * time.Second
	t.Cleanup(server.Close)
	return sourceFixture{server: server, root: root, trace: trace, commit: reg.Commit}
}

func (f sourceFixture) post(t *testing.T, path, body string, callers ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", f.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, caller := range callers {
		req.Header.Add(modproto.HeaderCaller, caller)
	}
	resp, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func expectSourceError(t *testing.T, resp *http.Response, status int, code string) string {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || len(raw) > modproto.MaxServiceErrorBody {
		t.Fatalf("error body length %d, err %v", len(raw), err)
	}
	se, ok := errors.AsType[*modproto.ServiceError](modproto.DecodeServiceError(raw, resp.StatusCode))
	if !ok || se.Status != status || se.Code != code || se.Msg == "" {
		t.Fatalf("got %d %q, want %d %s", resp.StatusCode, raw, status, code)
	}
	return se.Msg
}

func (f sourceFixture) control(t *testing.T, path, id string, valid bool) {
	t.Helper()
	resp := f.post(t, path, fmt.Sprintf(`{"id":%q}`, id), "core")
	if !valid {
		expectSourceError(t, resp, 404, "not_found")
		return
	}
	raw, err := io.ReadAll(resp.Body)
	var out storeproto.SourceID
	if err != nil || resp.StatusCode != 200 || modproto.DecodeServiceResult(raw, &out) != nil || out.ID != id {
		t.Fatalf("control %s: %d %s (%v)", path, resp.StatusCode, raw, err)
	}
}

type sourceReader struct {
	io.Closer
	kind, id string
	lines    *bufio.Reader
}

func (f sourceFixture) open(t *testing.T, kind, name string) (*sourceReader, storeproto.SourceEvent) {
	t.Helper()
	resp := f.post(t, storeproto.OpenPath, fmt.Sprintf(`{"kind":%q,"selector":"team/%s"}`, kind, name), "core")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != storeproto.StreamContentType {
		t.Fatalf("open %s %s: %d %v", kind, name, resp.StatusCode, resp.Header)
	}
	s := &sourceReader{Closer: resp.Body, kind: kind, lines: bufio.NewReader(resp.Body)}
	first := s.next(t)
	s.id = first.ID
	return s, first
}

func (s *sourceReader) next(t *testing.T) storeproto.SourceEvent {
	t.Helper()
	line, err := s.lines.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read event: %v", err)
	}
	e, err := storeproto.DecodeEvent(s.kind, line)
	if err != nil || (s.id != "" && e.ID != s.id) {
		t.Fatalf("event for %s: %q, %v", s.id, line, err)
	}
	return e
}

// Sequential source tests put a controlled git on PATH.
func TestHeldSourceImage(t *testing.T) {
	f := serveSources(t, "")
	checkout := filepath.Join(f.root, "images/demo")
	s, pre := f.open(t, "auto", "demo")
	if pre.Event != "preflight" || pre.Path == checkout || pre.SourcePath != checkout || pre.Commit != f.commit || pre.Name != "demo" {
		t.Fatalf("automatic preflight: %+v", pre)
	}
	if _, err := os.Stat(f.trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Git fetch ran at open: %v", err)
	}
	f.control(t, storeproto.CheckPath, s.id, false)
	f.control(t, storeproto.ConfirmPath, rand.Text(), false)
	f.control(t, storeproto.ConfirmPath, s.id, true)
	f.control(t, storeproto.ConfirmPath, s.id, false)
	var logs bytes.Buffer
	ready := s.next(t)
	for ready.Event == "log" {
		logs.Write(ready.Data)
		ready = s.next(t)
	}
	if ready.Event != "ready" || ready.Path == pre.Path || !bytes.Contains(logs.Bytes(), []byte("restore skills-lock.json in ")) {
		t.Fatalf("prepared event %+v, %d log bytes", ready, logs.Len())
	}
	f.control(t, storeproto.CheckPath, rand.Text(), false)
	f.control(t, storeproto.CheckPath, s.id, true)
	for _, path := range []string{ready.Path, pre.Path} {
		if _, err := os.Stat(filepath.Join(path, "Tariboyfile.yaml")); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	manual, first := f.open(t, "image", "demo")
	if first.Event != "preflight" || first.Path != checkout || first.SourcePath != checkout || first.ID == s.id {
		t.Fatalf("manual preflight: %+v", first)
	}
	f.control(t, storeproto.CheckPath, s.id, false)
	for _, path := range []string{ready.Path, pre.Path} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale path %s: %v", path, err)
		}
	}
	f.control(t, storeproto.ConfirmPath, manual.id, true)
	e := manual.next(t)
	for e.Event == "log" {
		e = manual.next(t)
	}
	if e.Event != "ready" || e.Path == checkout {
		t.Fatalf("working copy: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(e.Path, "../../.agents/skills/demo/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if trace, err := os.ReadFile(f.trace); err != nil || string(trace) != "run\nrun\n" {
		t.Fatalf("Git fetch invocations: %s %v", trace, err)
	}
}

func TestHeldSourceDisconnect(t *testing.T) {
	f := serveSources(t, "exec sleep 60")
	old, pre := f.open(t, "auto", "demo")
	old.Close()
	s, _ := f.open(t, "auto", "demo")
	f.control(t, storeproto.ConfirmPath, old.id, false)
	if _, err := os.Stat(pre.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned export: %v", err)
	}
	if _, err := os.Stat(f.trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned source ran Git fetch: %v", err)
	}
	f.control(t, storeproto.ConfirmPath, s.id, true)
	var logs bytes.Buffer
	for !bytes.Contains(logs.Bytes(), []byte("restore skills-lock.json in ")) {
		e := s.next(t)
		if e.Event != "log" {
			t.Fatalf("expected log, got %+v", e)
		}
		logs.Write(e.Data)
	}
	if !testutil.WaitFor(5*time.Second, func() bool {
		_, err := os.Stat(f.trace)
		return err == nil
	}) {
		t.Fatal("Git fetch did not start")
	}
	f.control(t, storeproto.ConfirmPath, s.id, false)
	f.control(t, storeproto.CheckPath, s.id, false)
	s.Close()
	wf, ready := f.open(t, "workflow", "demo")
	if ready.Event != "ready" || ready.Path != filepath.Join(f.root, "workflows/demo") {
		t.Fatalf("workflow: %+v", ready)
	}
	f.control(t, storeproto.ConfirmPath, wf.id, false)
	f.control(t, storeproto.CheckPath, wf.id, true)
	wf.Close()
	f.open(t, "image", "demo")
	f.control(t, storeproto.CheckPath, wf.id, false)
}

func TestHeldSourceRequests(t *testing.T) {
	f := serveSources(t, "exit 1")
	for _, path := range []string{storeproto.OpenPath, storeproto.ConfirmPath, storeproto.CheckPath} {
		for _, callers := range [][]string{nil, {"operator"}, {"module:tasks"}, {"core", "core"}} {
			expectSourceError(t, f.post(t, path, "{}", callers...), 403, "forbidden")
		}
		for _, body := range []string{"{", "{} {}", `{"id":"wrong"}`, `{"kind":"auto","selector":"team/demo","extra":false}`} {
			expectSourceError(t, f.post(t, path, body, "core"), 400, "bad_request")
		}
	}
	for _, kind := range []string{"image", "workflow", "auto"} {
		open := func(selector string) *http.Response {
			return f.post(t, storeproto.OpenPath, fmt.Sprintf(`{"kind":%q,"selector":%q}`, kind, selector), "core")
		}
		expectSourceError(t, open("../a"), 400, "bad_store")
		expectSourceError(t, open("missing/demo"), 404, "store_not_found")
	}
	// Auto checks the committed layers at open and classifies a bad
	// layer as ErrInvalid. Manual parsing happens later in Prepare.
	msg := expectSourceError(t, f.post(t, storeproto.OpenPath, `{"kind":"auto","selector":"team/broken"}`, "core"), 400, "bad_store")
	if !strings.Contains(msg, "Tariboyfile.yaml") {
		t.Fatalf("missing layer diagnostic: %s", msg)
	}
	if msg := expectSourceError(t, f.post(t, storeproto.OpenPath, `{"kind":"image","selector":"team/missing"}`, "core"), 500, "internal"); strings.Contains(msg, f.root) {
		t.Fatalf("internal diagnostic exposed %s", msg)
	}
	for item, code := range map[string]string{"broken": "bad_imagefile", "demo": "internal"} {
		s, _ := f.open(t, "image", item)
		f.control(t, storeproto.ConfirmPath, s.id, true)
		e := s.next(t)
		for e.Event == "log" {
			e = s.next(t)
		}
		if e.Event != "error" || e.Code != code {
			t.Fatalf("preparation failure: %+v", e)
		}
		if item == "broken" && (e.Status != 400 || !strings.Contains(e.Message, "Tariboyfile.yaml")) {
			t.Fatalf("missing image diagnostic: %+v", e)
		}
		if _, err := s.lines.ReadByte(); err != io.EOF {
			t.Fatalf("expected EOF after error: %v", err)
		}
	}
}

func TestHeldSourceLogChunks(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	stream := sourceStream{ctx: t.Context(), id: rand.Text(), kind: "image", w: w}
	want := append(make([]byte, 2*storeproto.MaxLogBytes), "partial"...)
	if n, err := stream.Write(want); err != nil || n != len(want) {
		t.Fatalf("wrote %d, err %v", n, err)
	}
	reader := sourceReader{kind: stream.kind, id: stream.id, lines: bufio.NewReader(w.Body)}
	var got []byte
	for range 3 {
		got = append(got, reader.next(t).Data...)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("wrong log contents (%d bytes)", len(got))
	}
}

type brokenStream struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *brokenStream) SetWriteDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func (w *brokenStream) FlushError() error {
	if w.deadline.IsZero() {
		return errors.New("unbounded flush")
	}
	if w.Flushed {
		return io.ErrClosedPipe
	}
	w.Flush()
	return nil
}

func TestHeldSourceLogWriteFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &brokenStream{ResponseRecorder: httptest.NewRecorder()}
	s := &sourceStream{ctx: ctx, cancel: cancel, id: rand.Text(), kind: "image", w: w}
	n, err := s.Write(make([]byte, storeproto.MaxLogBytes+1))
	if n != storeproto.MaxLogBytes || !errors.Is(err, io.ErrClosedPipe) || ctx.Err() == nil || !w.deadline.IsZero() {
		t.Fatalf("wrote %d, err %v, context %v, deadline %v", n, err, ctx.Err(), w.deadline)
	}
}

// Sequential because serveSources sets PATH.
func TestHeldSourceLimits(t *testing.T) {
	f := serveSources(t, "exit 1")
	large := strings.Repeat(" ", modproto.MaxServiceRequestBody+1)
	expectSourceError(t, f.post(t, storeproto.OpenPath, large, "core"), 413, "too_large")
	body := fmt.Sprintf(`{"kind":"image","selector":%q}`, strings.Repeat("<", modproto.MaxServiceErrorBody/2))
	expectSourceError(t, f.post(t, storeproto.OpenPath, body, "core"), 500, "internal")
}
