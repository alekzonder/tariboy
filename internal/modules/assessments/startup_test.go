package assessments

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
)

func TestAssessmentStartup(t *testing.T) {
	t.Parallel()
	m := New("1.2.3")
	h := m.Handler()
	probe := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/commands/assessment.ls", strings.NewReader("{}")))
		if rec.Code != want {
			t.Fatalf("got %d %s, want %d", rec.Code, rec.Body.String(), want)
		}
	}
	probe(503)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, modkit.Env{Workdir: dir, Core: modkit.NewClient("", "")}) }()
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("start: %v", err)
	}
	probe(200)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	probe(503)
	if err := New("1.2.3").Start(ctx, modkit.Env{Workdir: dir}); err == nil {
		t.Fatal("accepted a core without projection reads")
	}
}
