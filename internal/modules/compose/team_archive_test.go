package compose

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
)

func TestTeamArchiveExportAndUploadPreview(t *testing.T) {
	t.Parallel()
	m := New("1")
	m.current = teamFixture(t)
	mux := m.Handler()
	exported := httptest.NewRecorder()
	mux.ServeHTTP(exported, httptest.NewRequest(http.MethodGet, "/api/groups/crew/export", nil))
	if exported.Code != 200 || exported.Header().Get("Content-Type") != "application/gzip" || exported.Header().Get("Content-Disposition") != `attachment; filename="tariboy-team.tar.gz"` {
		t.Fatalf("export %d %v %s", exported.Code, exported.Header(), exported.Body.String())
	}
	preview := httptest.NewRecorder()
	mux.ServeHTTP(preview, httptest.NewRequest(http.MethodPost, "/api/team-imports", exported.Body))
	var env struct {
		OK     bool           `json:"ok"`
		Result TeamImportPlan `json:"result"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &env); err != nil || !env.OK || env.Result.Team != "crew" || len(env.Result.Images) != 0 || len(env.Result.Agents) != 1 || env.Result.Agents[0].Action != "reuse" {
		t.Fatalf("preview %d %s %v", preview.Code, preview.Body, err)
	}
	for _, cmd := range m.Commands {
		if cmd.Path != "team.import.archive.plan" {
			continue
		}
		if cmd.HTTP.Method != "GET" || cmd.HTTP.Path != "/api/team-imports/{id}/plan" {
			t.Fatalf("route %+v", cmd.HTTP)
		}
		got, err := cmd.Handler(t.Context(), modkit.Request{Params: map[string]any{"id": env.Result.ImportID}})
		if err != nil || !reflect.DeepEqual(got, env.Result) {
			t.Fatalf("plan %+v %v", got, err)
		}
		return
	}
	t.Fatal("missing archive plan")
}

func TestTeamArchiveLimitsAndCleanup(t *testing.T) {
	t.Parallel()
	c := teamFixture(t)
	for _, size := range []int64{-1, 256<<20 + 1} {
		r := httptest.NewRequest(http.MethodPost, "/api/team-imports", nil)
		r.ContentLength = size
		w := httptest.NewRecorder()
		c.previewTeam(w, r)
		if w.Code != 413 || !strings.Contains(w.Body.String(), "archive_too_large") {
			t.Fatalf("size %d: %s", size, w.Body)
		}
	}
	var buf bytes.Buffer
	if err := c.imports.Export(t.Context(), "team", []byte("version: 99\n"), &buf); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c.previewTeam(w, httptest.NewRequest(http.MethodPost, "/api/team-imports", &buf))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "bad_compose") {
		t.Fatalf("bad preview %d %s", w.Code, w.Body)
	}
	if entries, err := os.ReadDir(c.imports.StagingRoot); err != nil || len(entries) != 0 {
		t.Fatalf("staging files %v, %v", entries, err)
	}
}
