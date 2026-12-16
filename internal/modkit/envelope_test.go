package modkit

import (
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func TestWriteErrorCarriesDetails(t *testing.T) {
	t.Parallel()
	data := map[string]any{"missing": []string{"a"}}
	rec := httptest.NewRecorder()
	modkit.WriteError(rec, modkit.Error{Status: 409, Code: "conflict", Msg: "m", Data: data})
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
