package storesource

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestControlAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reply string
		status      int
	}{
		{"partial", ack[:len(ack)-1], 200},
		{"truncated", ack, 200},
		{"wrong ID", strings.Replace(ack, id, otherID, 1), 200},
		{"trailing", ack + "{}", 200},
		{"oversize", ack + strings.Repeat(" ", modproto.MaxServiceErrorBody), 200},
		{"media", ack, 200},
		{"stale", ack, 200},
		{"lost", "", 0},
		{"redirect", ack, 307},
		{"refused", busy, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, check := range []bool{false, true} {
				first := preflight
				if check {
					first = ready
				}
				h := serve(t, func(h *testHost, w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == storeproto.OpenPath {
						hold(w, r, first)
						return
					}
					if tc.status == 0 {
						panic(http.ErrAbortHandler)
					}
					switch tc.name {
					case "truncated":
						w.Header().Set("Content-Length", "1000")
					case "stale":
						h.stale.Store(true)
					case "media":
						w.Header().Set("Content-Type", "text/plain")
					}
					w.Header().Set("Location", storeproto.CheckPath)
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.reply)
				})
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				p := New(h)
				open := p.OpenImage
				if check {
					open = p.OpenWorkflow
				}
				src, err := open(ctx, "dev/basic")
				if err != nil {
					t.Fatal(err)
				}
				if check {
					err = src.Check(ctx)
				} else {
					_, err = src.Prepare(ctx, nil)
				}
				if err == nil || ctx.Err() != nil || h.calls.Load() != 2 || h.releases.Load() != 1 {
					t.Fatalf("check=%v got %v, %d calls, %d releases", check, err, h.calls.Load(), h.releases.Load())
				}
				if tc.name == "refused" {
					se, ok := errors.AsType[*modproto.ServiceError](err)
					if !ok || se.Status != 409 || se.Code != "store_busy" {
						t.Fatalf("untyped error %v", err)
					}
				}
			}
		})
	}
}

func TestAfterReady(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"eof", "whitespace", "new event", "caller", "pin", "stale"} {
		t.Run(tc, func(t *testing.T) {
			release, lost := make(chan struct{}), make(chan struct{})
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != storeproto.OpenPath {
					io.WriteString(w, ack)
					return
				}
				defer close(release)
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				flush(w, ready)
				select {
				case <-r.Context().Done():
					return
				case <-lost:
				}
				switch tc {
				case "eof":
					return
				case "whitespace":
					flush(w, " ")
				case "new event":
					flush(w, ready)
				}
				<-r.Context().Done()
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			src, err := New(h).OpenWorkflow(ctx, "dev/basic")
			if err != nil {
				t.Fatal(err)
			}
			if src.Path != "/dev/workflows/basic" || src.Check(ctx) != nil {
				t.Fatal("not ready")
			}
			switch tc {
			case "caller":
				cancel()
			case "pin":
				h.cancel()
			case "stale":
				h.stale.Store(true)
			default:
				close(lost)
			}
			if tc != "stale" {
				wait(t, src.Done())
			}
			if src.Check(t.Context()) == nil || h.calls.Load() != 2 {
				t.Fatal("checked dead source")
			}
			wait(t, release)
		})
	}
}

func TestPreparationFailure(t *testing.T) {
	t.Parallel()
	logLine := `{"event":"log","id":"` + id + `","data":"YQ=="}` + "\n"
	failure := `{"event":"error","id":"` + id + `","status":422,"code":"bad_lock","message":"bad lock"}` + "\n"
	for name, last := range map[string]string{
		"wrong ID":         strings.Replace(prepared, id, otherID, 1),
		"second preflight": preflight,
		"extra":            prepared + "x",
		"unterminated":     strings.TrimSpace(prepared),
		"error":            failure,
		"bad writer":       prepared,
		"short write":      prepared,
		"cancel":           "",
	} {
		t.Run(name, func(t *testing.T) {
			signalled, released := make(chan struct{}), make(chan struct{})
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == storeproto.ConfirmPath {
					close(signalled)
					io.WriteString(w, ack)
					return
				}
				defer close(released)
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				flush(w, preflight)
				select {
				case <-signalled:
				case <-r.Context().Done():
					return
				}
				flush(w, logLine+last)
				if name != "unterminated" {
					<-r.Context().Done()
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			src, err := New(h).OpenImage(ctx, "dev/basic")
			if err != nil {
				t.Fatal(err)
			}
			prep, stop := context.WithCancel(ctx)
			defer stop()
			_, err = src.Prepare(prep, writerFunc(func(p []byte) (int, error) {
				switch name {
				case "short write":
					return 0, nil
				case "bad writer":
					return 0, io.ErrClosedPipe
				case "cancel":
					stop()
				}
				return len(p), nil
			}))
			if err == nil || ctx.Err() != nil {
				t.Fatalf("got %v", err)
			}
			if name == "error" {
				se, ok := errors.AsType[*modproto.ServiceError](err)
				if !ok || se.Code != "bad_lock" || se.Status != 422 {
					t.Fatalf("lost service error %v", err)
				}
			}
			if name == "bad writer" && !errors.Is(err, io.ErrClosedPipe) || name == "short write" && !errors.Is(err, io.ErrShortWrite) {
				t.Fatalf("lost writer error %v", err)
			}
			wait(t, released)
			if _, err := src.Prepare(ctx, nil); err == nil || h.calls.Load() != 2 {
				t.Fatal("replayed confirm")
			}
		})
	}
}

func TestOpeningCancellation(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"", preflight[:10]} {
		waiting := make(chan struct{})
		h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
			if first != "" {
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				flush(w, first)
			}
			close(waiting)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := New(h).OpenImage(ctx, "dev/basic"); err == nil {
				t.Error("accepted cancelled open")
			}
		}()
		wait(t, waiting)
		cancel()
		wait(t, done)
	}
}

func TestBlockedControl(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"caller", "provider", "stream"} {
		t.Run(source, func(t *testing.T) {
			waiting, drop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == storeproto.OpenPath {
					w.Header().Set("Content-Type", storeproto.StreamContentType)
					flush(w, ready)
					select {
					case <-r.Context().Done():
					case <-drop:
					}
					return
				}
				flush(w, ack)
				close(waiting)
				<-r.Context().Done()
			})
			src, err := New(h).OpenWorkflow(t.Context(), "dev/basic")
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				defer close(done)
				if src.Check(ctx) == nil {
					t.Error("accepted unfinished acknowledgement")
				}
			}()
			wait(t, waiting)
			switch source {
			case "caller":
				cancel()
			case "provider":
				h.cancel()
			case "stream":
				close(drop)
			}
			wait(t, done)
			wait(t, src.Done())
		})
	}
}

func TestInvalidPreflight(t *testing.T) {
	t.Parallel()
	for _, line := range []string{prepared, strings.Replace(preflight, "basic", "other", 1), preflight + prepared} {
		h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) { hold(w, r, line) })
		if src, err := New(h).OpenImage(t.Context(), "dev/basic"); err == nil {
			src.Close()
			t.Fatal("accepted invalid preflight")
		}
	}
}

func TestUnsolicitedBeforeConfirm(t *testing.T) {
	t.Parallel()
	for name, message := range map[string]string{
		"ready": prepared,
		"log":   `{"event":"log","id":"` + id + `","data":"YQ=="}` + "\n",
		"eof":   "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opened := make(chan struct{})
			h := serve(t, func(_ *testHost, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != storeproto.OpenPath {
					io.WriteString(w, ack)
					return
				}
				w.Header().Set("Content-Type", storeproto.StreamContentType)
				flush(w, preflight)
				select {
				case <-opened:
				case <-r.Context().Done():
					return
				}
				if message != "" {
					flush(w, message)
					<-r.Context().Done()
				}
			})
			src, err := New(h).OpenImage(t.Context(), "dev/basic")
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			close(opened)
			wait(t, src.Done())
			if path, err := src.Prepare(t.Context(), nil); err == nil || path != "" || h.calls.Load() != 1 {
				t.Fatalf("unexpected confirm after early %s: path=%q err=%v calls=%d", name, path, err, h.calls.Load())
			}
		})
	}
}
