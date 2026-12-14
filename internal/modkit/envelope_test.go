package modkit

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
)

func TestWriteErrorCarriesDetails(t *testing.T) {
	t.Parallel()
	data := map[string]any{"missing": []string{"a"}}
	rec := httptest.NewRecorder()
	WriteError(rec, Error{Status: 409, Code: "conflict", Msg: "m", Data: data})
	want := `{"error":{"code":"conflict","details":{"missing":["a"]},"message":"m"},"ok":false}` + "\n"
	if rec.Code != 409 || rec.Body.String() != want {
		t.Fatalf("got %d %q, want 409 %q", rec.Code, rec.Body.String(), want)
	}
	ref := httptest.NewRecorder()
	api.WriteErrData(ref, 409, "conflict", "m", data)
	if ref.Body.String() != rec.Body.String() || ref.Header().Get("Content-Type") != rec.Header().Get("Content-Type") {
		t.Fatalf("modkit %q differs from api %q", rec.Body.String(), ref.Body.String())
	}
}

// Data makes Error non-comparable, so errors.Is needs the Is method to keep
// matching a package-level sentinel such as the scripts module's errNotReady.
func TestErrorStillMatchesSentinelWithErrorsIs(t *testing.T) {
	t.Parallel()
	sentinel := Error{Status: 503, Code: "unavailable", Msg: "not ready"}
	if !errors.Is(fmt.Errorf("wrapped: %w", sentinel), sentinel) {
		t.Fatal("errors.Is does not match an equal Error")
	}
	if errors.Is(Error{Status: 503, Code: "other", Msg: "not ready"}, sentinel) {
		t.Fatal("errors.Is matched a different Error")
	}
	withData := Error{Code: "c", Data: map[string]any{"k": 1}}
	if !errors.Is(withData, Error{Code: "c", Data: map[string]any{"k": 1}}) || errors.Is(withData, Error{Code: "c"}) {
		t.Fatal("errors.Is does not compare Data")
	}
}

func TestWriteErrorOmitsEmptyDetails(t *testing.T) {
	t.Parallel()
	want := `{"error":{"code":"bad","message":"m"},"ok":false}` + "\n"
	for name, data := range map[string]map[string]any{"nil": nil, "empty": {}} {
		rec := httptest.NewRecorder()
		WriteError(rec, Error{Status: http.StatusBadRequest, Code: "bad", Msg: "m", Data: data})
		if rec.Body.String() != want {
			t.Fatalf("%s: body %q, want %q", name, rec.Body.String(), want)
		}
	}
}
