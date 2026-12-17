package moduleapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const imageBytes = "compressed\x00image\xff"

func testArtifact() modproto.ImageArtifact {
	return modproto.ImageArtifact{Ref: "one:latest", Digest: "digest", Capabilities: []string{"z", "a"}, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(imageBytes))), Size: int64(len(imageBytes))}
}

type testArtifacts struct {
	opened, target string
	received       modproto.ImageArtifact
	body           string
	calls          int
	closed         bool
	err            error
	afterRead      func(context.Context) error
}

type artifactStream struct {
	io.Reader
	provider *testArtifacts
}

type revokingExport struct {
	*testArtifacts
	revoke func()
}

func (p revokingExport) OpenImageArtifact(context.Context, string) (modproto.ImageArtifact, io.ReadCloser, error) {
	stream := revokingBody{strings.NewReader(imageBytes), p.revoke}
	return testArtifact(), artifactStream{stream, p.testArtifacts}, nil
}

func TestImageTransferExportRevoked(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	p := revokingExport{&testArtifacts{}, func() { reg.Revoke(tok) }}
	h := New(Config{Tokens: reg, ImageArtifacts: p}).PrivateHandler()
	w := httptest.NewRecorder()
	defer func() {
		if v := recover(); v != http.ErrAbortHandler || !p.closed || bytes.HasSuffix(w.Body.Bytes(), []byte(imageBytes)) {
			t.Errorf("revoked export: panic=%v closed=%t body=%q", v, p.closed, w.Body)
		}
	}()
	h.ServeHTTP(w, transferRequest(t, "export", tok))
}

func (s artifactStream) Close() error {
	s.provider.closed = true
	return nil
}

func (p *testArtifacts) OpenImageArtifact(ctx context.Context, ref string) (modproto.ImageArtifact, io.ReadCloser, error) {
	p.calls++
	p.opened = ref
	return testArtifact(), artifactStream{strings.NewReader(p.body), p}, p.err
}

func (p *testArtifacts) ValidateImageArtifact(ctx context.Context, meta modproto.ImageArtifact, r io.Reader) error {
	p.calls++
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	p.received = meta
	p.body = string(raw)
	if p.afterRead != nil {
		return p.afterRead(ctx)
	}
	return p.err
}

func (p *testArtifacts) InstallImageArtifact(ctx context.Context, meta modproto.ImageArtifact, target string, r io.Reader) (modproto.ImageInstallResult, error) {
	if err := p.ValidateImageArtifact(ctx, meta, r); err != nil {
		return modproto.ImageInstallResult{}, err
	}
	p.target = target
	return modproto.ImageInstallResult{Ref: target, Digest: "new"}, nil
}

func storesToken(t *testing.T, reg *modulehost.TokenRegistry, perms ...string) string {
	t.Helper()
	return callbackToken(t, reg, "stores", perms...)
}

func callbackToken(t *testing.T, reg *modulehost.TokenRegistry, name string, perms ...string) string {
	t.Helper()
	host := modulehost.NewHost(modulehost.HostConfig{Tokens: reg, ModulesDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t)})
	t.Cleanup(host.StopAll)
	env, err := host.AddEmbedded(modulehost.Manifest{Name: name, Version: "1", ProtocolVersion: 2, Permissions: perms})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(name) })
	return env.Token
}

func transferRequest(t *testing.T, action, tok string) *http.Request {
	t.Helper()
	raw := []byte(`{"ref":"one"}`)
	media := "application/json"
	if action != "export" {
		var target *string
		if action == "apply" {
			name := "two:latest"
			target = &name
		}
		header, err := modproto.ImageTransferHeader(testArtifact(), target)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(header, imageBytes...)
		media = "application/octet-stream"
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", modproto.APIPrefix+"images/"+action, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", media)
	return req
}

func transferCall(h http.Handler, r *http.Request) *environmentWriter {
	w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, r)
	return w
}

func TestImageTransferGuard(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	missing := storesToken(t, reg)
	disk, _ := reg.Mint(modulehost.Identity{Name: "stores", Bundled: true, Protocol: 2, Permissions: []string{"images.portable"}})
	// Inject an impossible grant after admission, to check dispatch independently.
	wrong := readToken(t, reg, "images.latest")
	id, _ := reg.Resolve(wrong)
	id.Permissions[0] = "images.portable"
	p := &testArtifacts{}
	a := New(Config{Tokens: reg, ImageArtifacts: p})
	h := a.PrivateHandler()
	absent := New(Config{Tokens: reg}).PrivateHandler()
	for _, action := range []string{"export", "validate", "apply"} {
		for _, tc := range []struct {
			handler http.Handler
			token   string
			status  int
		}{{a, tok, 404}, {h, "missing", 401}, {h, missing, 403}, {h, disk, 403}, {h, wrong, 403}, {absent, tok, 503}} {
			req := transferRequest(t, action, tc.token)
			req.Header.Set("X-Tariboy-Caller", "stores")
			w := transferCall(tc.handler, req)
			if w.Code != tc.status || w.read.IsZero() || w.write.IsZero() {
				t.Errorf("%s: got %d %s, deadlines %v %v, want bounded %d", action, w.Code, w.Body, w.read, w.write, tc.status)
			}
		}
	}
	if p.calls != 0 {
		t.Fatal("unauthorized provider call")
	}
}

func TestImageTransfer(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	p := &testArtifacts{body: imageBytes}
	h := New(Config{Tokens: reg, ImageArtifacts: p}).PrivateHandler()
	w := transferCall(h, transferRequest(t, "export", tok))
	header, err := modproto.ImageTransferHeader(testArtifact(), nil)
	want := append(header, imageBytes...)
	if err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Content-Length") != strconv.Itoa(len(want)) || !bytes.Equal(w.Body.Bytes(), want) || p.opened != "one" || !p.closed || time.Until(w.write) < 10*time.Second {
		t.Fatalf("export: %d %v %q %v provider=%+v", w.Code, w.Header(), w.Body, err, p)
	}
	for _, action := range []string{"validate", "apply"} {
		*p = testArtifacts{}
		w = &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
		p.afterRead = func(ctx context.Context) error {
			if !w.read.IsZero() || !w.write.IsZero() {
				t.Error("network deadline during provider work")
			}
			return ctx.Err()
		}
		h.ServeHTTP(w, transferRequest(t, action, tok))
		if w.Code != 200 || w.write.IsZero() || w.Header().Get("Content-Type") != "application/json" || !reflect.DeepEqual(p.received, testArtifact()) || p.body != imageBytes || p.calls != 1 {
			t.Fatalf("%s: got %d %s provider=%+v", action, w.Code, w.Body, p)
		}
		if action == "validate" {
			var result modproto.ImageValidationResult
			if modproto.DecodeServiceResult(w.Body.Bytes(), &result) != nil || !result.Valid {
				t.Errorf("validation: %s", w.Body)
			}
		} else {
			var result modproto.ImageInstallResult
			if modproto.DecodeServiceResult(w.Body.Bytes(), &result) != nil || result.Ref != "two:latest" || result.Digest != "new" || result.Reused || p.target != result.Ref {
				t.Errorf("install: %s, target %q", w.Body, p.target)
			}
		}
	}
}

func TestImageTransferErrors(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	p := &testArtifacts{}
	h := New(Config{Tokens: reg, ImageArtifacts: p, Log: quiet()}).PrivateHandler()
	for _, tc := range []struct {
		action string
		status int
		code   string
		err    error
	}{
		{"export", 404, "image_not_exportable", errors.New("cannot export")},
		{"validate", 400, "bad_archive", errors.New("capability unavailable")},
		{"apply", 409, "image_import_failed", errors.New("version conflict")},
		{"apply", 422, "invalid", &modproto.ServiceError{Status: 422, Code: "invalid", Msg: "invalid image"}},
		{"apply", 500, "internal", errors.New(strings.Repeat("<", modproto.MaxServiceErrorBody))},
	} {
		*p = testArtifacts{err: tc.err}
		w := transferCall(h, transferRequest(t, tc.action, tok))
		var typed *modproto.ServiceError
		err := modproto.DecodeServiceError(w.Body.Bytes(), w.Code)
		if w.Code != tc.status || w.Body.Len() > modproto.MaxServiceErrorBody || !errors.As(err, &typed) || typed.Code != tc.code || tc.status != 500 && typed.Msg != tc.err.Error() || p.calls != 1 {
			t.Errorf("%s: got %d %.150s; calls=%d", tc.action, w.Code, w.Body, p.calls)
		}
	}
	*p = testArtifacts{body: "short"}
	defer func() {
		if v := recover(); v != http.ErrAbortHandler || !p.closed {
			t.Errorf("short export should abort and close, panic=%v closed=%t", v, p.closed)
		}
	}()
	transferCall(h, transferRequest(t, "export", tok))
}

func TestImageTransferMalformed(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	p := &testArtifacts{}
	h := New(Config{Tokens: reg, ImageArtifacts: p}).PrivateHandler()
	for _, action := range []string{"validate", "apply", "export"} {
		req := transferRequest(t, action, tok)
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []func(*http.Request){
			func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
			func(r *http.Request) { r.Header.Add("Content-Type", "application/json") },
			func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
			func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(`{"ref":"a","ref":"b"}`)) },
			func(r *http.Request) { r.Body = io.NopCloser(bytes.NewReader(raw[:len(raw)-1])) },
			func(r *http.Request) { r.Body = io.NopCloser(bytes.NewReader(append(raw, '!'))) },
		} {
			r := transferRequest(t, action, tok)
			bad(r)
			w := transferCall(h, r)
			if w.Code != 400 {
				t.Errorf("%s: malformed transfer gave %d %q", action, w.Code, w.Body)
			}
		}
		if action != "export" {
			for _, n := range []int64{-1, req.ContentLength - 1, req.ContentLength + 1, 1 << 32} {
				r := transferRequest(t, action, tok)
				r.ContentLength = n
				w := transferCall(h, r)
				if w.Code != 400 {
					t.Errorf("%s: length %d gave %d %q", action, n, w.Code, w.Body)
				}
			}
		}
		if p.body != "" || p.opened != "" {
			t.Fatalf("invalid %s accepted by provider", action)
		}
	}
}

func TestImageTransferLifetime(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"during-upload", "after-upload", "waiting"} {
		for _, reason := range []string{"revoke", "stop", "daemon", "client"} {
			t.Run(phase+"/"+reason, func(t *testing.T) {
				reg := modulehost.NewTokenRegistry(nil)
				tok := storesToken(t, reg, "images.portable")
				p := &testArtifacts{}
				done := make(chan struct{})
				a := New(Config{Tokens: reg, ImageArtifacts: p, DaemonDone: done})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				req := transferRequest(t, "apply", tok).WithContext(ctx)
				want := 503
				stop := func() { close(done) }
				switch reason {
				case "revoke":
					stop = func() { reg.Revoke(tok) }
					want = 401
				case "stop":
					stop = a.StopOperations
				case "client":
					stop = cancel
				}
				if phase == "during-upload" {
					raw, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatal(err)
					}
					req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw[:len(raw)-1]), revokingBody{bytes.NewReader(raw[len(raw)-1:]), sync.OnceFunc(stop)}))
				} else {
					p.afterRead = func(ctx context.Context) error {
						stop()
						// The provider can win the lock before the cancellation
						// goroutine runs, then check Err immediately.
						if phase == "after-upload" && ctx.Err() == nil {
							t.Error("provider observed a live context after cancellation")
						}
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(3 * time.Second):
							t.Fatal("provider wait was not canceled")
						}
						return nil
					}
				}
				w := transferCall(a.PrivateHandler(), req)
				if w.Code != want || p.target != "" || phase == "during-upload" && p.body != "" {
					t.Fatalf("got %d %q, provider=%+v", w.Code, w.Body, p)
				}
			})
		}
	}
}

func TestImageTransferCommittedApply(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "images.portable")
	p := &testArtifacts{afterRead: func(context.Context) error {
		// Revocation just after publication cannot turn success into refusal.
		reg.Revoke(tok)
		return nil
	}}
	h := New(Config{Tokens: reg, ImageArtifacts: p}).PrivateHandler()
	w := transferCall(h, transferRequest(t, "apply", tok))
	if w.Code != 200 || p.calls != 1 || p.target != "two:latest" {
		t.Errorf("committed apply: %d %q provider=%+v", w.Code, w.Body, p)
	}
}
