package moduleapi

import (
	"net/http"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badRedelivery(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid redelivery audit request")
}

// strictBody has already checked JSON syntax and raw UTF-8. Reject unpaired
// surrogate escapes, which encoding/json would silently replace with U+FFFD.
func validAuditID(value string, raw []byte) bool {
	if value == "" || len(value) > 256 {
		return false
	}
	codeUnit := func(hex []byte) rune {
		n, _ := strconv.ParseUint(string(hex), 16, 16)
		return rune(n)
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		first := codeUnit(raw[i+1 : i+5])
		i += 4
		if !utf16.IsSurrogate(first) {
			continue
		}
		if i+6 >= len(raw) || string(raw[i+1:i+3]) != `\u` || utf16.DecodeRune(first, codeUnit(raw[i+3:i+7])) == utf8.RuneError {
			return false
		}
		i += 6
	}
	return true
}

func (a *API) redeliveryAvailable(w http.ResponseWriter, r *http.Request, id modulehost.Identity) bool {
	if !id.CanAuditRedelivery() {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module may not audit redeliveries")
		return false
	}
	select {
	case <-id.Lifetime():
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
		return false
	case <-a.operationsStopped:
	case <-a.cfg.DaemonDone:
	case <-r.Context().Done():
	default:
		if a.cfg.Agents != nil && a.cfg.AuditRedelivery != nil {
			return true
		}
	}
	unavailable(w, "redelivery audit")
	return false
}

func (a *API) postRedeliveryAudit(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if !a.redeliveryAvailable(w, r, id) {
		return
	}
	name := r.PathValue("name")
	var req modproto.RedeliveryAuditRequest
	fields := strictBody(w, r, &req, badRedelivery, "iteration_id", "subject", "failures", "pause_s", "last_status")
	if fields == nil {
		return
	}
	if !agent.ValidName(name) || !validAuditID(req.IterationID, fields["iteration_id"]) || !validAuditID(req.Subject, fields["subject"]) ||
		req.Failures < 1 || req.Failures > 64 || req.PauseS < 1 {
		badRedelivery(w)
		return
	}
	switch req.LastStatus {
	case "timeout", "harness_error", "no_i_am_done":
	default:
		badRedelivery(w)
		return
	}
	_, found, err := a.cfg.Agents.GetAgent(name)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "redelivery audit agent", err)
		return
	}
	if !found {
		api.WriteErr(w, http.StatusNotFound, modproto.CodeAgentNotFound, "agent not found")
		return
	}
	// The body read or agent lookup may have outlived this token or daemon.
	if !a.redeliveryAvailable(w, r, id) {
		return
	}
	a.cfg.AuditRedelivery(name, req)
	api.WriteOK(w, modproto.RedeliveryAuditResponse{Attempted: true})
}
