package compose

import (
	"io"
	"net/http"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func teamRoutes() []modproto.Route {
	return []modproto.Route{
		{Method: http.MethodGet, Path: "/api/groups/{name}/export"},
		{Method: http.MethodPost, Path: "/api/team-imports"},
	}
}

func (s *state) exportTeam(w http.ResponseWriter, r *http.Request) {
	team, err := s.renderTeam(r.Context(), r.PathValue("name"))
	if err != nil {
		modkit.WriteError(w, modkit.Error{Code: "team_export_failed", Msg: callbackError(err).Error()})
		return
	}
	if err := os.MkdirAll(s.imports.StagingRoot, 0o700); err != nil {
		modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "cannot stage export"})
		return
	}
	temp, err := os.CreateTemp(s.imports.StagingRoot, ".team-export-*.tar.gz")
	if err != nil {
		modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "cannot stage export"})
		return
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := s.imports.Export(r.Context(), team.Name, []byte(team.YAML), temp); err != nil {
		modkit.WriteError(w, modkit.Error{Status: 409, Code: "team_not_exportable", Msg: err.Error()})
		return
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "cannot read export"})
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="tariboy-team.tar.gz"`)
	_, _ = io.Copy(w, temp)
}

func (s *state) previewTeam(w http.ResponseWriter, r *http.Request) {
	const maxUpload = 256 << 20
	if r.ContentLength < 0 || r.ContentLength > maxUpload {
		modkit.WriteError(w, modkit.Error{Status: 413, Code: "archive_too_large", Msg: "team archive size is missing or exceeds 256 MiB"})
		return
	}
	defer r.Body.Close()
	preview, err := s.imports.Preview(r.Context(), http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	if err != nil {
		modkit.WriteError(w, modkit.Error{Code: "bad_archive", Msg: err.Error()})
		return
	}
	plan, err := s.planPreview(r.Context(), preview)
	if err != nil {
		modkit.WriteError(w, modkit.Error{Code: "bad_compose", Msg: callbackError(err).Error()})
		return
	}
	modkit.WriteOK(w, plan)
}
