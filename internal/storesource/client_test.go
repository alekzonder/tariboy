package storesource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const (
	id        = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	otherID   = "ZZZZZZZZZZZZZZZZZZZZZZZZZZ"
	ack       = `{"ok":true,"result":{"id":"` + id + `"}}`
	busy      = `{"ok":false,"error":{"code":"store_busy","message":"busy","details":{"name":"dev"}}}`
	ready     = `{"event":"ready","id":"` + id + `","path":"/dev/workflows/basic"}` + "\n"
	prepared  = `{"event":"ready","id":"` + id + `","path":"/assembly"}` + "\n"
	preflight = `{"event":"preflight","id":"` + id + `","name":"basic","path":"/dev/images/basic","source_path":"/dev/images/basic","commit":"","lock_digest":""}` + "\n"
)

type testHost struct {
	path                  string
	pins, calls, releases atomic.Int32
	stale                 atomic.Bool
	cancel                context.CancelFunc
}

type testPin struct {
	*testHost
	ctx context.Context
}

func (h *testHost) PinStoreSource(ctx context.Context) (plugins.StoreSourcePin, bool) {
	h.pins.Add(1)
	if h.stale.Load() {
		return nil, false
	}
	ctx, h.cancel = context.WithCancel(ctx)
	return &testPin{h, ctx}, true
}

func (p *testPin) Context() context.Context { return p.ctx }

func (p *testPin) Alive() bool { return !p.stale.Load() && p.ctx.Err() == nil }

func (p *testPin) Release() { p.releases.Add(1); p.cancel() }

func (p *testPin) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", p.path)
}

func serve(t *testing.T, handler func(*testHost, http.ResponseWriter, *http.Request)) *testHost {
	t.Helper()
	h := &testHost{path: filepath.Join(testutil.ShortDir(t), "stores.sock")}
	listener, err := net.Listen("unix", h.path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls.Add(1)
		// Reading the POST to EOF lets net/http monitor the held connection.
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request: %v", err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if r.Method != "POST" || r.Host != "module" || r.Header.Get(modproto.HeaderCaller) != "core" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("wrong request %s %s %v", r.Method, r.Host, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		handler(h, w, r)
	})}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return h
}

func flush(w http.ResponseWriter, text string) {
	io.WriteString(w, text)
	w.(http.Flusher).Flush()
}

func hold(w http.ResponseWriter, r *http.Request, text string) {
	w.Header().Set("Content-Type", storeproto.StreamContentType)
	flush(w, text)
	<-r.Context().Done()
}

func wait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for source")
	}
}

func TestImageConversation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"image", "auto"} {
		t.Run(kind, func(t *testing.T) {
			confirm, partial, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
			logStarted := make(chan struct{})
			commit, lock := "", ""
			first := preflight
			if kind == "auto" {
				commit, lock = strings.Repeat("a", 40), "sha256:"+strings.Repeat("b", 64)
				first = strings.Replace(preflight, `"commit":"","lock_digest":""`, `"commit":"`+commit+`","lock_digest":"`+lock+`"`, 1)
				first = strings.Replace(first, "/dev/", "/export/", 1)
			}
			chunk := bytes.Repeat([]byte{0xff, 0}, storeproto.MaxLogBytes/2)
			logLine, err := storeproto.EncodeEvent(kind, storeproto.SourceEvent{Event: "log", ID: id, Data: chunk})
			if err != nil {
				t.Fatal(err)
			}
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.URL.Path == storeproto.OpenPath {
					defer close(released)
					req, err := storeproto.DecodeOpenRequest(raw)
					if err != nil || req.Kind != kind || req.Selector != "dev/basic" {
						t.Errorf("open %s %v", raw, err)
					}
					w.Header().Set("Content-Type", storeproto.StreamContentType)
					flush(w, first[:30])
					flush(w, first[30:])
					select {
					case <-confirm:
					case <-r.Context().Done():
						return
					}
					flush(w, string(logLine[:10]))
					close(logStarted)
					flush(w, string(logLine[10:]))
					select {
					case <-partial:
					case <-r.Context().Done():
						return
					}
					flush(w, strings.Repeat(string(logLine), 4)+prepared)
					<-r.Context().Done()
					return
				}
				var control storeproto.SourceID
				if json.Unmarshal(raw, &control) != nil || control.ID != id {
					t.Errorf("control %s", raw)
				}
				switch r.URL.Path {
				case storeproto.ConfirmPath:
					close(confirm)
					// The installer can start writing before the acknowledgement.
					select {
					case <-logStarted:
					case <-r.Context().Done():
						return
					}
				case storeproto.CheckPath:
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				io.WriteString(w, ack)
			})
			p := New(h)
			open := p.OpenImage
			if kind == "auto" {
				open = p.OpenAuto
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			src, err := open(ctx, "dev/basic")
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			if src.Commit != commit || src.LockDigest != lock || src.SourcePath != "/dev/images/basic" || src.Name != "basic" || src.Path == "" || h.calls.Load() != 1 {
				t.Fatal("wrong preflight")
			}
			var out bytes.Buffer
			prepareCtx, end := context.WithCancel(ctx)
			path, err := src.Prepare(prepareCtx, writerFunc(func(p []byte) (int, error) {
				if out.Len() == 0 {
					close(partial)
				}
				return out.Write(p)
			}))
			end()
			if err != nil || path != "/assembly" || !bytes.Equal(out.Bytes(), bytes.Repeat(chunk, 5)) {
				t.Fatalf("prepare %q log bytes %d error %v", path, out.Len(), err)
			}
			for range 2 {
				checkCtx, stop := context.WithCancel(ctx)
				err = src.Check(checkCtx)
				stop()
				if err != nil {
					t.Fatal(err)
				}
			}
			if h.calls.Load() != 4 || h.pins.Load() != 1 {
				t.Fatal("unexpected request count or pin")
			}
			src.Close()
			src.Close()
			wait(t, released)
			if h.releases.Load() != 1 || src.Check(ctx) == nil {
				t.Fatal("closed lease accepted or released twice")
			}
		})
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestOpenBusy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reply     string
		status          int
		retry, workflow bool
	}{
		{"image", busy, 409, true, false},
		{"workflow", busy, 409, false, true},
		{"wrong status", busy, 400, false, false},
		{"blank message", strings.Replace(busy, `"busy"`, `""`, 1), 409, false, false},
		{"different code", strings.Replace(busy, "store_busy", "other", 1), 409, false, false},
		{"extra bytes", busy + "junk", 409, false, false},
		{"duplicate", strings.Replace(busy, `"ok":false`, `"ok":true,"ok":false`, 1), 409, false, false},
		{"bad unicode", strings.Replace(busy, "dev", `\ud800`, 1), 409, false, false},
		{"truncated", busy, 409, false, false},
		{"redirect", busy, 307, false, false},
		{"lost", "", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := serve(t, func(h *testHost, w http.ResponseWriter, r *http.Request) {
				if h.calls.Load() > 1 {
					hold(w, r, preflight)
					return
				}
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				if tc.name == "truncated" {
					w.Header().Set("Content-Length", "1000")
				}
				w.Header().Set("Location", storeproto.OpenPath)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.reply)
			})
			p := New(h)
			open := p.OpenImage
			if tc.workflow {
				open = p.OpenWorkflow
			}
			src, err := open(t.Context(), "dev/basic")
			if src != nil {
				src.Close()
			}
			if tc.retry {
				if err != nil || h.calls.Load() != 2 {
					t.Fatalf("expected one retry, got %d calls, %v", h.calls.Load(), err)
				}
				return
			}
			if h.calls.Load() != 1 || err == nil {
				t.Fatalf("unexpected replay or success: %d %v", h.calls.Load(), err)
			}
			se, ok := errors.AsType[*modproto.ServiceError](err)
			isBusy := ok && se.Status == 409 && se.Code == "store_busy"
			if isBusy != tc.workflow || isBusy && se.Data["name"] != "dev" {
				t.Fatalf("invalid busy error: %#v", err)
			}
		})
	}
}

func TestOpenFraming(t *testing.T) {
	t.Parallel()
	exact := strings.Repeat(" ", storeproto.MaxLineBytes-len(ready)) + ready
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"exact", exact, true},
		{"over", " " + exact, false},
		{"invalid id", strings.Replace(ready, id, "bad", 1), false},
		{"wrong workflow", strings.Replace(ready, "basic", "other", 1), false},
		{"no newline", strings.TrimSuffix(ready, "\n"), false},
		{"wrong phase", preflight, false},
		{"blank", "\n" + ready, false},
		{"buffered byte", ready + " ", false},
		{"media", ready, false},
		{"duplicate media", ready, false},
		{"encoded", ready, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				switch tc.name {
				case "media":
					w.Header().Set("Content-Type", storeproto.StreamContentType+";oops")
				case "duplicate media":
					w.Header().Add("Content-Type", storeproto.StreamContentType)
				case "encoded":
					w.Header().Set("Content-Encoding", "gzip")
				}
				flush(w, tc.body)
				if tc.name != "no newline" {
					<-r.Context().Done()
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			src, err := New(h).OpenWorkflow(ctx, "dev/basic")
			if src != nil {
				src.Close()
			}
			if (err == nil) != tc.valid || ctx.Err() != nil || h.releases.Load() != 1 {
				t.Fatalf("open %v, releases %d", err, h.releases.Load())
			}
		})
	}
}
