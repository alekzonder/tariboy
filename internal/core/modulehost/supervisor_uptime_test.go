package modulehost

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// healthyThenExitRunner starts lives that pass the handshake and the first
// health check, then exit at once.
type healthyThenExitRunner struct{ line string }

func (r *healthyThenExitRunner) Start(SpawnSpec, io.Writer) (ProcHandle, error) {
	h := &fakeHandle{hs: make(chan HandshakeResult, 1), done: make(chan struct{})}
	h.hs <- HandshakeResult{Line: []byte(r.line)}
	close(h.done)
	return h, nil
}

// backoffAfterLives runs a supervisor over lives that turn healthy and exit,
// and returns the first n backoff delays it waited. clock is the supervisor's
// clock; minUptime is its MinUptime (0 keeps the default).
func backoffAfterLives(t *testing.T, clock func() time.Time, minUptime time.Duration, n int) []time.Duration {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "p.sock")
	status := 200
	healthServer(t, sock, &status)
	m, _ := ParseManifest([]byte(goodManifest))
	line := `{"name":"echo","version":"0.1.0","types":["mail-sink"],"protocol_version":1,"socket":"` + sock + `"}`

	const handshakeTimeout = 777 * time.Millisecond
	const healthInterval = 999 * time.Millisecond
	var mu sync.Mutex
	var delays []time.Duration
	after := func(d time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		if d == handshakeTimeout || d == healthInterval {
			return ch
		}
		mu.Lock()
		delays = append(delays, d)
		mu.Unlock()
		ch <- time.Now()
		return ch
	}
	sup := NewSupervisor(SupervisorConfig{
		Name: "echo", Manifest: m,
		Spec:   SpawnSpec{Name: "echo", Socket: sock},
		Runner: &healthyThenExitRunner{line: line}, Client: NewClient(sock),
		OnState: func(string, map[string]any) {}, Clock: clock, After: after, Log: discardLog,
		HandshakeTimeout: handshakeTimeout, HealthInterval: healthInterval, MinUptime: minUptime,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sup.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.After(5 * time.Second)
	for {
		mu.Lock()
		got := append([]time.Duration(nil), delays...)
		mu.Unlock()
		if len(got) >= n {
			return got[:n]
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %d backoff delays, got %v", n, got)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// A life that turns healthy and exits within the minimum uptime does not
// reset the backoff: a module whose Start fails after its socket answers
// /health must not restart every 500 ms forever.
func TestBackoffGrowsWhenHealthyLivesAreShort(t *testing.T) {
	t.Parallel()
	fixed := time.Unix(1_000_000, 0)
	got := backoffAfterLives(t, func() time.Time { return fixed }, 0, 4)
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff delays = %v, want %v", got, want)
		}
	}
}

// A life that stayed up past the minimum uptime starts again from the first
// delay.
func TestBackoffResetsAfterMinUptime(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Minute)
		return now
	}
	got := backoffAfterLives(t, clock, 10*time.Second, 3)
	for _, d := range got {
		if d != 500*time.Millisecond {
			t.Fatalf("backoff delays = %v, want the first delay after every long life", got)
		}
	}
}

func TestDefaultMinUptimeIsThirtySeconds(t *testing.T) {
	t.Parallel()
	if got := NewSupervisor(SupervisorConfig{}).cfg.MinUptime; got != 30*time.Second {
		t.Fatalf("default MinUptime = %v, want 30s", got)
	}
}
