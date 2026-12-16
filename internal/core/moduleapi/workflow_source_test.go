package moduleapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/internal/testutil/storefixture"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const sourcePath = modproto.APIPrefix + "stores/workflow-source"
const sourceBody = `{"selector":"team/demo"}`

func sourceReader() modulehost.Identity {
	return modulehost.Identity{Name: "reader", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermStoresWorkflowsRead}}
}

func TestWorkflowSourceAuth(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg})
	stopped := New(Config{Tokens: reg, Stores: &storesource.Provider{}})
	stopped.StopOperations()
	id := sourceReader()
	valid, _ := reg.Mint(id)
	revoked, _ := reg.Mint(id)
	reg.Revoke(revoked)
	id.Protocol = 1
	v1, _ := reg.Mint(id)
	id.Protocol, id.Bundled = 2, false
	external, _ := reg.Mint(id)
	id.Bundled, id.Permissions = true, nil
	unpermitted, _ := reg.Mint(id)
	for _, path := range []string{sourcePath, sourcePath + "/id/check"} {
		for _, tc := range []struct {
			api          *API
			token, query string
			status       int
		}{
			{a, "", "", 401},
			{a, "", "?token=" + valid, 401},
			{a, revoked, "", 401},
			{a, v1, "", 403},
			{a, external, "", 403},
			{a, unpermitted, "", 403},
			{a, valid, "", 503},
			{stopped, valid, "", 503},
		} {
			rr := call(tc.api, "POST", path+tc.query, tc.token, "{}")
			if rr.Code != tc.status || strings.Contains(rr.Body.String(), "plg-") {
				t.Errorf("%s = %d, want %d without credentials", path, rr.Code, tc.status)
			}
		}
	}
}

func TestWorkflowSourcePayloads(t *testing.T) {
	t.Parallel()
	a := New(Config{Tokens: modulehost.NewTokenRegistry(nil), Stores: &storesource.Provider{}, Log: quiet()})
	tok, _ := a.cfg.Tokens.Mint(sourceReader())
	for _, path := range []string{sourcePath, sourcePath + "/id/check"} {
		invalid := []string{
			"", "null", "[", "[]", "{} {}", sourceBody + " true",
			`{"owner":"x"}`, `{"selector":null}`, `{"selector":2}`, `{"Selector":"team/demo"}`,
			`{"selector":"team/demo","selector":"team/demo"}`,
			`{"selector":"team/demo","path":"/tmp"}`,
			`{"selector":"team/demo","owner":"reader"}`,
		}
		if path == sourcePath {
			invalid = append(invalid, "{}")
		} else {
			invalid = append(invalid, sourceBody)
		}
		for _, body := range invalid {
			if rr := call(a, "POST", path, tok, body); rr.Code != 400 {
				t.Errorf("%s %q = %d", path, body, rr.Code)
			}
		}
		for _, chunked := range []bool{false, true} {
			req := httptest.NewRequest("POST", path, strings.NewReader("{}"+strings.Repeat(" ", maxBodyBytes)))
			if chunked {
				req.ContentLength = -1
			}
			req.Header.Set("X-Module-Token", tok)
			rr := httptest.NewRecorder()
			a.ServeHTTP(rr, req)
			if rr.Code != 413 || errCode(t, rr) != "too_large" {
				t.Errorf("%s large chunked=%t: %d", path, chunked, rr.Code)
			}
		}
	}
}

func sourceFixture(t *testing.T, wrap func(http.Handler) http.Handler) (*API, string, string, chan struct{}, *storefixture.Fixture) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "workflows", "demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f := storefixture.New(t, t.TempDir(), wrap)
	if _, err := f.Catalog.Add(t.Context(), "team", root, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var log bytes.Buffer
	a := New(Config{Tokens: modulehost.NewTokenRegistry(nil), Stores: f.Provider, DaemonDone: done, Log: slog.New(slog.NewTextHandler(&log, nil))})
	tok, err := a.cfg.Tokens.Mint(sourceReader())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.StopOperations()
		if strings.Contains(log.String(), "plg-") {
			t.Error("credential in log")
		}
	})
	return a, tok, dir, done, f
}

func TestWorkflowSourceSelector(t *testing.T) {
	t.Parallel()
	a, tok, dir, _, f := sourceFixture(t, nil)
	reject := func(selector string, status int, code, message string) {
		t.Helper()
		rr := call(a, "POST", sourcePath, tok, fmt.Sprintf(`{"selector":%q}`, selector))
		var env struct{ Error struct{ Message string } }
		if rr.Code != status || errCode(t, rr) != code || json.Unmarshal(rr.Body.Bytes(), &env) != nil || env.Error.Message != message {
			t.Fatalf("%s = %d %s, want %d %s %s", selector, rr.Code, rr.Body, status, code, message)
		}
	}
	for _, bad := range []string{"team", "../demo", "team/..", "team/a/b", "/tmp/demo"} {
		reject(bad, 400, "bad_store", fmt.Sprintf(`invalid Store selector %q (want store/workflow)`, bad))
	}
	reject("other/demo", 404, "store_not_found", "Store not found: other")
	const masked = "internal error, see daemon log"
	reject("team/missing", 500, "internal", masked)
	file := filepath.Join(dir, "Workflowfile.yaml")
	for _, path := range []string{filepath.Dir(filepath.Dir(dir)), filepath.Dir(dir), dir, file} {
		if err := os.Rename(path, path+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".real", path); err != nil {
			t.Fatal(err)
		}
		kind := "real directory"
		if path == file {
			kind = "regular file"
		}
		reject("team/demo", 400, "bad_store", "unsafe Store path: "+path+" is not a "+kind)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".real", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	reject("team/demo", 500, "internal", masked)
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	reject("team/demo", 400, "bad_store", "unsafe Store path: "+file+" is not a regular file")
	if _, err := f.Catalog.DB.Exec("DROP TABLE image_stores"); err != nil {
		t.Fatal(err)
	}
	reject("team/demo", 500, "internal", masked)
}

func openSource(t *testing.T, a *API, tok, dir string) (string, io.ReadCloser) {
	t.Helper()
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	t.Cleanup(a.StopOperations)
	req, _ := http.NewRequestWithContext(t.Context(), "POST", srv.URL+sourcePath, strings.NewReader(sourceBody))
	req.Header.Set("X-Module-Token", tok)
	client := srv.Client()
	client.Timeout = 20 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	line, err := bufio.NewReader(resp.Body).ReadBytes('\n')
	var env struct {
		OK     bool
		Result modproto.WorkflowSourceResponse
	}
	if err != nil || resp.StatusCode != 200 || strings.Contains(string(line), "plg-") || json.Unmarshal(line, &env) != nil || !env.OK || env.Result.ID == "" || env.Result.Path != dir {
		t.Fatalf("invalid opening response or leaked token: %d, %v", resp.StatusCode, err)
	}
	return env.Result.ID, resp.Body
}

// The package-wide catalog lock makes lease tests sequential.
func TestWorkflowSourceLease(t *testing.T) {
	for _, end := range []string{"close", "revoke", "stop", "daemon", "stores"} {
		t.Run(end, func(t *testing.T) {
			a, tok, dir, done, f := sourceFixture(t, nil)
			id, body := openSource(t, a, tok, dir)
			check := sourcePath + "/" + id + "/check"
			same, _ := a.cfg.Tokens.Mint(sourceReader())
			foreign := sourceReader()
			foreign.Name = "other"
			other, _ := a.cfg.Tokens.Mint(foreign)
			for _, tc := range []struct{ token, path string }{{tok, sourcePath + "/unknown/check"}, {same, check}, {other, check}} {
				if rr := call(a, "POST", tc.path, tc.token, "{}"); rr.Code != 404 || errCode(t, rr) != "not_found" {
					t.Fatalf("foreign check = %d", rr.Code)
				}
			}
			c := f.Catalog
			if _, unlock, err := c.PrepareWorkflowBuildContext(t.Context(), "team/demo", time.Millisecond); !errors.Is(err, stores.ErrCatalogBusy) {
				if unlock != nil {
					unlock()
				}
				t.Fatalf("second acquisition: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			conn, err := c.DB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.ExecContext(ctx, "UPDATE image_stores SET ref=ref"); err != nil {
				t.Fatal(err)
			}
			rr := call(a, "POST", check, tok, "{}")
			var ack struct {
				Result modproto.WorkflowSourceCheckResponse
			}
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &ack) != nil || ack.Result.ID != id || strings.Contains(rr.Body.String(), "plg-") {
				t.Fatalf("invalid confirmation: %d", rr.Code)
			}
			conn.Close()
			raced := make(chan int, 1)
			go func() { raced <- call(a, "POST", check, tok, "{}").Code }()
			switch end {
			case "close":
				body.Close()
			case "stores":
				f.Stop()
				if _, err := io.ReadAll(body); err != nil {
					t.Fatal(err)
				}
				if rr := call(a, "POST", sourcePath, tok, sourceBody); rr.Code != 503 || errCode(t, rr) != "module_unavailable" {
					t.Fatalf("provider stopped: %d %s", rr.Code, rr.Body)
				}
			case "revoke":
				a.cfg.Tokens.Revoke(tok)
			case "stop":
				a.StopOperations()
			case "daemon":
				close(done)
			}
			if status := <-raced; status != 200 && status != 401 && status != 404 && status != 503 {
				t.Fatalf("racing check = %d", status)
			}
			_, release, err := c.PrepareWorkflowBuildContext(t.Context(), "team/demo", 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if end == "close" {
				fresh, _ := openSource(t, a, tok, dir)
				if fresh == id || call(a, "POST", check, tok, "{}").Code != 404 {
					t.Fatal("old ID accepted after reacquisition")
				}
			}
		})
	}
}

// Sequential because this must reacquire the global catalog lock promptly.
func TestWorkflowSourceFailedOpening(t *testing.T) {
	a, tok, _, _, f := sourceFixture(t, nil)
	for _, failWrite := range []bool{true, false} {
		req := httptest.NewRequest("POST", sourcePath, strings.NewReader(sourceBody))
		req.Header.Set("X-Module-Token", tok)
		w := lostOpening{httptest.NewRecorder(), failWrite}
		a.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("opening failed early: %d", w.Code)
		}
		_, release, err := f.Catalog.PrepareWorkflowBuildContext(t.Context(), "team/demo", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}

func TestWorkflowSourceBlockedBody(t *testing.T) {
	t.Parallel()
	a := New(Config{Tokens: modulehost.NewTokenRegistry(nil), Stores: &storesource.Provider{}})
	tok, _ := a.cfg.Tokens.Mint(sourceReader())
	srv := httptest.NewServer(a)
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(7 * time.Second))
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: local\r\nAuthorization: Bearer %s\r\nContent-Length: 42\r\n\r\n{", sourcePath, tok)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("blocked request = %d", resp.StatusCode)
	}
}

type queuedSourceWriter struct {
	*httptest.ResponseRecorder
	waiting chan struct{}
}

func (w queuedSourceWriter) SetWriteDeadline(d time.Time) error {
	if d.IsZero() {
		close(w.waiting)
	}
	return nil
}

// Sequential because this holds the global catalog lock across a request.
func TestWorkflowSourceQueued(t *testing.T) {
	for _, end := range []string{"disconnect", "stop", "revoke", "daemon", "busy"} {
		t.Run(end, func(t *testing.T) {
			a, tok, _, done, f := sourceFixture(t, nil)
			_, unlock, err := f.Catalog.PrepareWorkflowBuildContext(t.Context(), "team/demo", 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "POST", sourcePath, strings.NewReader(sourceBody))
			req.Header.Set("X-Module-Token", tok)
			w := queuedSourceWriter{httptest.NewRecorder(), make(chan struct{})}
			returned := make(chan struct{})
			go func() { defer close(returned); a.ServeHTTP(w, req) }()
			select {
			case <-w.waiting:
			case <-time.After(time.Second):
				t.Fatal("did not enter wait")
			}
			timeout := time.Second
			switch end {
			case "disconnect":
				cancel()
			case "stop":
				a.StopOperations()
			case "revoke":
				a.cfg.Tokens.Revoke(tok)
			case "daemon":
				close(done)
			case "busy":
				timeout = 12 * time.Second
			}
			select {
			case <-returned:
				if strings.Contains(w.Body.String(), `"path"`) {
					t.Fatal("queued request leaked path")
				}
				if end == "busy" && (w.Code != 409 || errCode(t, w.ResponseRecorder) != "store_busy") {
					t.Fatalf("busy = %d %s", w.Code, w.Body)
				}
			case <-time.After(timeout):
				t.Fatal("queued request stuck")
			}
		})
	}
}

func TestWorkflowSourceLostBeforeReady(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	a, tok, _, _, _ := sourceFixture(t, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			panic(http.ErrAbortHandler)
		})
	})
	rr := call(a, "POST", sourcePath, tok, sourceBody)
	if rr.Code != 503 || errCode(t, rr) != "module_unavailable" || attempts.Load() != 1 {
		t.Fatalf("lost source = %d %s after %d attempts", rr.Code, rr.Body, attempts.Load())
	}
}

func TestWorkflowSourceReplacementDuringCheck(t *testing.T) {
	// Hold the old process's acknowledgement while the new process opens
	// independently. Neither the old check nor its cleanup may affect it.
	started, resume, released := make(chan struct{}), make(chan struct{}, 1), make(chan struct{})
	defer close(resume)
	old := rand.Text()
	var opened, checked atomic.Bool
	a, tok, dir, _, _ := sourceFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == storeproto.OpenPath && opened.CompareAndSwap(false, true) {
				// Drain the request so net/http can detect stream disconnection.
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				_ = json.NewEncoder(w).Encode(storeproto.SourceEvent{Event: storeproto.EventReady, ID: old, Path: "/old/demo"})
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
				close(released)
				return
			}
			if r.URL.Path == storeproto.CheckPath && checked.CompareAndSwap(false, true) {
				close(started)
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"ok":true,"result":{"id":%q}}`, old)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	id, body := openSource(t, a, tok, "/old/demo")
	done := make(chan int, 1)
	go func() { done <- call(a, "POST", sourcePath+"/"+id+"/check", tok, "{}").Code }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("check did not reach Stores")
	}
	fresh, _ := openSource(t, a, tok, dir)
	resume <- struct{}{}
	if got := <-done; got != 404 {
		t.Fatalf("stale check = %d", got)
	}
	body.Close()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("old source was not released")
	}
	if rr := call(a, "POST", sourcePath+"/"+fresh+"/check", tok, "{}"); rr.Code != 200 {
		t.Fatalf("replacement lost: %d %s", rr.Code, rr.Body)
	}
}
