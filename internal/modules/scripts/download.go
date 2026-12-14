package scripts

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// downloadRoute is the raw operator route of a whole run log.
const downloadRoute = "/api/agents/{name}/script-runs/{id}/download"

// agentNameRE is agent.ValidName's pattern; the module may not import
// internal/core/agent.
var agentNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// serveDownload streams the whole log of one run as an attachment, with the
// statuses, headers and body of the daemon's serveScriptLogDownload. The log
// is opened through the supervisor's checked open.
func (m *Module) serveDownload(w http.ResponseWriter, r *http.Request) {
	agentName, runID := r.PathValue("name"), r.PathValue("id")
	if !agentNameRE.MatchString(agentName) || runID == "" {
		modkit.WriteError(w, modkit.Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: "invalid agent or script run"})
		return
	}
	// Only the open uses the store; the stream does not hold the state.
	var filename string
	opened, err := m.with(func(s *state) (any, error) {
		file, name, err := s.ctl.OpenScriptLog(agentName, runID)
		filename = name
		return file, err
	})
	if errors.Is(err, errNotReady) {
		modkit.WriteError(w, errNotReady)
		return
	}
	file, _ := opened.(io.ReadCloser)
	if err != nil || file == nil {
		modkit.WriteError(w, modkit.Error{Status: http.StatusNotFound, Code: "not_found", Msg: "script run log not found"})
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeAttachmentPart(filename)+`"`)
	_, _ = io.Copy(w, file)
}

// safeAttachmentPart is the daemon's api.safeAttachmentPart.
func safeAttachmentPart(value string) string {
	var out strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "audit"
	}
	return out.String()
}
