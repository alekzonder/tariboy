package modkit

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// A core whose socket appears only after the module started is waited for:
// the call is repeated until the socket answers.
func TestWaitForCoreWaitsForTheSocket(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(testutil.ShortDir(t), "core.sock")
	client := NewClient(sock, "t")
	go func() {
		time.Sleep(150 * time.Millisecond)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
		})}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
	}()
	var calls atomic.Int32
	err := WaitForCore(context.Background(), func(ctx context.Context) error {
		calls.Add(1)
		_, err := client.Agents(ctx)
		return err
	})
	if err != nil {
		t.Fatalf("WaitForCore = %v, want nil once the socket listens", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("calls = %d, want a retry before the socket listened", calls.Load())
	}
}

// An answer of a reachable core, a 401 or a 500, ends the wait at once.
func TestWaitForCoreReturnsAnAnswerAtOnce(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no", status)
		}))
		client := NewClient(sock, "t")
		calls := 0
		err := WaitForCore(context.Background(), func(ctx context.Context) error {
			calls++
			_, err := client.Agents(ctx)
			return err
		})
		var ce *CoreError
		if !errors.As(err, &ce) || ce.Status != status || calls != 1 {
			t.Fatalf("status %d: err = %v after %d calls, want the CoreError after one call", status, err, calls)
		}
	}
}

// The wait ends when the context ends, promptly.
func TestWaitForCoreEndsOnContext(t *testing.T) {
	t.Parallel()
	client := NewClient(filepath.Join(testutil.ShortDir(t), "none.sock"), "t")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := WaitForCore(ctx, func(ctx context.Context) error {
		_, err := client.Agents(ctx)
		return err
	})
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("WaitForCore = %v after %s, want an error soon after the context ended", err, time.Since(start))
	}
}

// A core still unreachable after the bound ends the wait with the
// unreachable error.
func TestWaitForCoreGivesUpAfterTheBound(t *testing.T) {
	t.Parallel()
	client := NewClient(filepath.Join(testutil.ShortDir(t), "none.sock"), "t")
	start := time.Now()
	err := waitForCore(context.Background(), func(ctx context.Context) error {
		_, err := client.Agents(ctx)
		return err
	}, 200*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond)
	if !IsUnreachable(err) {
		t.Fatalf("err = %v, want the unreachable error", err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 3*time.Second {
		t.Fatalf("gave up after %s, want about the 200ms bound", d)
	}
}

func TestWaitForCoreBoundIsSixtySeconds(t *testing.T) {
	t.Parallel()
	if waitCoreBound != 60*time.Second {
		t.Fatalf("waitCoreBound = %v, want 60s", waitCoreBound)
	}
}
