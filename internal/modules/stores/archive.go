package stores

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func archiveRoutes() []modproto.Route {
	return []modproto.Route{
		{Method: http.MethodGet, Path: "/api/images/{ref}/export"},
		{Method: http.MethodPost, Path: "/api/image-imports"},
		{Method: http.MethodPost, Path: "/api/image-imports/{id}/apply"},
	}
}

func registerArchiveRoutes(mux *http.ServeMux, handler http.HandlerFunc) {
	for _, route := range archiveRoutes() {
		mux.HandleFunc(route.Method+" "+route.Path, handler)
	}
}

type archiveHandler struct {
	workdir string
	service imageportable.Service
}

func newArchiveHandler(workdir string, artifacts imageportable.Artifacts) http.Handler {
	return &archiveHandler{
		workdir: workdir,
		service: imageportable.Service{
			StagingRoot: filepath.Join(workdir, "image-imports"),
			Artifacts:   artifacts,
		},
	}
}

func interruptOnCancel(w http.ResponseWriter, r *http.Request) func() {
	// Canceling the module context alone does not interrupt an HTTP read
	// or write. Finish the deadline changes before returning the connection.
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.Context(), func() {
		defer close(interrupted)
		ctrl := http.NewResponseController(w)
		_ = ctrl.SetWriteDeadline(time.Now())
		if ctrl.SetReadDeadline(time.Now()) != nil {
			_ = r.Body.Close()
		}
	})
	return func() {
		if !stop() {
			<-interrupted
		}
	}
}

func (h *archiveHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer interruptOnCancel(w, r)()
	switch {
	case r.PathValue("ref") != "":
		h.export(w, r)
	case r.PathValue("id") != "":
		h.apply(w, r)
	default:
		h.preview(w, r)
	}
}

func (h *archiveHandler) export(w http.ResponseWriter, r *http.Request) {
	temp, err := os.CreateTemp(h.workdir, ".image-export-*.tar.gz")
	if err != nil {
		modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "cannot stage export"})
		return
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := h.service.Export(r.Context(), r.PathValue("ref"), temp); err != nil {
		modkit.WriteError(w, modkit.Error{Status: 404, Code: "image_not_exportable", Msg: err.Error()})
		return
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "cannot read export"})
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="tariboy-image.tar.gz"`)
	_, _ = io.Copy(w, temp)
}

func (h *archiveHandler) preview(w http.ResponseWriter, r *http.Request) {
	const maxUpload = 64 << 20
	if r.ContentLength < 0 || r.ContentLength > maxUpload {
		modkit.WriteError(w, modkit.Error{Status: 413, Code: "archive_too_large", Msg: "image archive size is missing or exceeds 64 MiB"})
		return
	}
	preview, err := h.service.Preview(r.Context(), http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	if err != nil {
		modkit.WriteError(w, modkit.Error{Status: 400, Code: "bad_archive", Msg: err.Error()})
		return
	}
	modkit.WriteOK(w, preview)
}

func (h *archiveHandler) apply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref string `json:"ref"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		modkit.WriteError(w, modkit.Error{Status: 400, Code: "bad_json", Msg: "request body is not valid JSON"})
		return
	}
	result, err := h.service.Apply(r.Context(), r.PathValue("id"), body.Ref)
	if err != nil {
		modkit.WriteError(w, modkit.Error{Status: 409, Code: "image_import_failed", Msg: err.Error()})
		return
	}
	modkit.WriteOK(w, result)
}
