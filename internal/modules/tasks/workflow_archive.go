package tasksmodule

import (
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/modkit"
)

func (m *Module) workflowArchiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/workflow-images/{name}/{tag}/export", m.workflowArchive(m.workflowExport))
	mux.HandleFunc("POST /api/workflow-image-imports", m.workflowArchive(m.workflowImport))
}

func (m *Module) workflowArchive(run func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.cfg.BaseDir == "" || !m.admitWorkflow() {
			modkit.WriteError(w, errUnavailable)
			return
		}
		defer m.workflowWG.Done()
		if err := run(w, r); err != nil {
			// The raw archive routes historically include the staging or store error.
			public, ok := workflowImageError(err).(modkit.Error)
			if !ok {
				public = modkit.Error{Status: 500, Code: "internal", Msg: err.Error()}
			}
			modkit.WriteError(w, public)
		}
	}
}

func (m *Module) workflowExport(w http.ResponseWriter, r *http.Request) error {
	temp, err := os.CreateTemp(m.cfg.BaseDir, ".workflow-export-*.tar.gz")
	if err != nil {
		return modkit.Error{Status: 500, Code: "internal", Msg: "cannot stage export"}
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := m.cfg.WorkflowImages.Export(temp, r.PathValue("name"), r.PathValue("tag")); err != nil {
		return err
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		return modkit.Error{Status: 500, Code: "internal", Msg: "cannot read export"}
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="tariboy-workflow-image.tar.gz"`)
	_, _ = io.Copy(w, temp)
	return nil
}

func (m *Module) workflowImport(w http.ResponseWriter, r *http.Request) error {
	const maxUpload = 64 << 20
	if r.ContentLength < 0 || r.ContentLength > maxUpload {
		return modkit.Error{Status: 413, Code: "archive_too_large", Msg: "workflow archive size is missing or exceeds 64 MiB"}
	}
	defer r.Body.Close()
	manifest, created, err := m.cfg.WorkflowImages.Import(r.Context(), http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength, filepath.Join(m.cfg.BaseDir, "workflow-image-imports"))
	if err != nil {
		return err
	}
	result, err := m.workflowResult(manifest, created)
	if err != nil {
		return err
	}
	modkit.WriteOK(w, result)
	return nil
}
