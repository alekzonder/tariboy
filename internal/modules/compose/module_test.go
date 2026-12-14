package compose

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

func TestComposeLifetime(t *testing.T) {
	t.Parallel()
	m := New("1")
	checkUnavailable := func() {
		t.Helper()
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/groups/crew/export", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("export returned %d, want unavailable", w.Code)
		}
	}
	checkUnavailable()
	// No setup provider. Team work must still be admitted, then canceled and drained.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	env := modkit.Env{Workdir: t.TempDir(), Core: moduleapitest.NewComposeClient(t, moduleapi.Config{})}
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, env) }()
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("stopped before ready: %v", err)
	}
	handler := m.command(func(s *state, work context.Context, _ modkit.Params) (any, error) {
		cancel()
		<-work.Done()
		select {
		case <-done:
			t.Fatal("released workdir with a pending command")
		default:
		}
		return nil, unavailable
	})
	if _, err := handler(t.Context(), modkit.Request{}); !errors.Is(err, unavailable) {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	checkUnavailable()
}
