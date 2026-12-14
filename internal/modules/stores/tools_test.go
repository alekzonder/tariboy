package stores

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func imageToolRequest(body string) *http.Request {
	r := httptest.NewRequest("POST", "/tools/image/build", strings.NewReader(body))
	r.Header.Set(modproto.HeaderCaller, "agent")
	r.Header.Set(modproto.HeaderAgent, "creator")
	return r
}

func TestAgentImageBuildTool(t *testing.T) {
	t.Parallel()
	const body = `{"agent":"spoof","name":"demo","path":"src/demo"}`
	for _, tc := range []struct {
		name, body, path, tag string
		tags                  []string
		err                   error
	}{
		{"default", body, "src/demo", "", []string{"1.0.0", "latest"}, nil},
		{"at limit", strings.Repeat(" ", 1<<20-len(body)) + body, "src/demo", "", []string{"latest"}, nil},
		{"explicit", `{"name":"demo","tag":"stable","path":"/src/demo"}`, "/src/demo", "stable", []string{"stable"}, nil},
		{"refused", body, "src/demo", "", nil, &modproto.ServiceError{Status: 400, Code: "build_failed", Msg: "plugin missing", Data: map[string]any{"plugin": "demo"}}},
		{"lost reply", body, "src/demo", "", nil, modkit.ErrStoreCallbackUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			var result modproto.AgentImageBuildResult
			if tc.err == nil {
				result = modproto.AgentImageBuildResult{Name: "demo", Tag: tc.tags[0], Tags: tc.tags, Digest: "digest", Layers: 3}
			}
			h := commandModule(t, &autoCore{build: func(_ context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
				calls++
				want := modproto.AgentImageBuildRequest{Agent: "creator", Name: "demo", Tag: tc.tag, Path: tc.path}
				if req != want {
					t.Fatalf("build request = %+v, want %+v", req, want)
				}
				return result, tc.err
			}})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, imageToolRequest(tc.body))
			if calls != 1 {
				t.Fatalf("build calls = %d, want 1, response %d %s", calls, w.Code, w.Body)
			}
			switch e := tc.err.(type) {
			case nil:
				var got modproto.AgentImageBuildResult
				if w.Code != 200 || modproto.DecodeServiceResult(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, result) {
					t.Fatalf("build response = %d %s, want %+v", w.Code, w.Body, result)
				}
			case *modproto.ServiceError:
				if got := modproto.DecodeServiceError(w.Body.Bytes(), w.Code); !reflect.DeepEqual(got, e) {
					t.Fatalf("refusal = %d %s, want %+v", w.Code, w.Body, e)
				}
			default:
				checkArchiveError(t, w, 500, "internal", "internal error, see daemon log")
			}
		})
	}
}

func TestAgentImageBuildToolInput(t *testing.T) {
	t.Parallel()
	h := commandModule(t, &autoCore{build: func(context.Context, modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
		t.Fatal("invalid request reached the builder")
		return modproto.AgentImageBuildResult{}, nil
	}})
	moduleCall(t, h, "GET", "/tools/image/build", "", 404)
	moduleCall(t, h, "POST", "/tools/image/build/extra", "{}", 404)
	check := func(r *http.Request, status int, code, message string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		checkArchiveError(t, w, status, code, message)
	}
	check(moduleRequest("POST", "/tools/image/build", `{"agent":"spoof","path":"x","name":"demo"}`), 403, "forbidden", "agent identity required")
	for _, body := range []string{"", `{"name":"demo"}`, `{"path":"x"}`} {
		check(imageToolRequest(body), 400, "missing_args", "name and path are required")
	}
	for _, body := range []string{"{", `{"name":1}`} {
		check(imageToolRequest(body), 400, "bad_json", "request body is not valid JSON")
	}
	declared := imageToolRequest("{}")
	declared.ContentLength = 1<<20 + 1
	check(declared, 413, "too_large", "request body exceeds the size limit")
	stream := imageToolRequest(strings.Repeat(" ", 1<<20) + "{")
	stream.ContentLength = -1
	check(stream, 413, "too_large", "request body exceeds the size limit")
}

func TestImageRoutesRuntime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		finish := make(chan struct{})
		canceled := make(chan struct{})
		core := &autoCore{build: func(ctx context.Context, _ modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
			<-ctx.Done()
			close(canceled)
			<-finish
			return modproto.AgentImageBuildResult{}, ctx.Err()
		}}
		m := New("1.2.3", t.TempDir())
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- m.Start(ctx, modkit.Env{Core: core, Workdir: dir}) }()
		select {
		case <-m.Ready():
		case err := <-done:
			t.Fatalf("start: %v", err)
		}
		db := m.current.catalog.DB
		h := m.Handler()
		export := archiveRequest(h, "GET", "/api/images/demo:latest/export", nil)
		if export.Code != 200 {
			t.Fatalf("export = %d %s", export.Code, export.Body)
		}
		p := archiveResult[imageportable.Preview](t, archiveRequest(h, "POST", "/api/image-imports", bytes.NewReader(export.Body.Bytes())))
		if info, err := os.Stat(filepath.Join(dir, "image-imports", p.ImportID)); err != nil || !info.IsDir() {
			t.Fatalf("missing preview in workdir: %v", err)
		}
		archiveResult[modproto.ImageInstallResult](t, archiveRequest(h, "POST", "/api/image-imports/"+p.ImportID+"/apply", nil))
		if core.closes != 1 || core.validations != 1 || len(core.targets) != 1 {
			t.Fatalf("archive callbacks: %+v", core.archiveCore)
		}
		w := httptest.NewRecorder()
		go h.ServeHTTP(w, imageToolRequest(`{"name":"demo","path":"src"}`))
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-canceled:
		default:
			t.Error("shutdown did not cancel the build")
		}
		if err := db.Ping(); err != nil {
			t.Errorf("database closed before callback returned: %v", err)
		}
		close(finish)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		checkArchiveError(t, w, 500, "internal", "internal error, see daemon log")
		if err := db.Ping(); err == nil {
			t.Fatal("database still open")
		}
	})
}
