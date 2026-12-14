package moduleapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

func badEnvironment(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid environment request")
}

// Check the original cancellation signals synchronously. A watcher can
// still be waiting to run when the request body or the response is ready.
func (a *API) environmentAvailable(ctx context.Context, id plugins.Identity) bool {
	select {
	case <-id.Lifetime():
	case <-a.operationsStopped:
	case <-a.cfg.DaemonDone:
	default:
		return a.cfg.Environment != nil && ctx.Err() == nil
	}
	return false
}

func environmentUnavailable(w http.ResponseWriter, id plugins.Identity) {
	select {
	case <-id.Lifetime():
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
	default:
		unavailable(w, "script environment")
	}
}

func (a *API) postEnvironment(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if !id.Bundled {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "script environments require a bundled module")
		return
	}
	if !a.environmentAvailable(r.Context(), id) {
		environmentUnavailable(w, id)
		return
	}
	var req modproto.EnvironmentRequest
	fields := strictBody(w, r, &req, badEnvironment, "scope", "agent")
	if fields == nil {
		return
	}
	global := req.Scope == "global" && fields["agent"] == nil
	if !global && (req.Scope != "agent" || !agent.ValidName(req.Agent)) {
		badEnvironment(w)
		return
	}

	// Allow the shell its 30 seconds and one second to drain its pipes.
	ctx, cancel := context.WithTimeout(r.Context(), 31*time.Second)
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-id.Lifetime():
		case <-a.operationsStopped:
		case <-a.cfg.DaemonDone:
		}
		cancel()
	}()
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	if !a.environmentAvailable(ctx, id) {
		_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
		environmentUnavailable(w, id)
		return
	}
	cwd, env, err := a.cfg.Environment(ctx, req.Agent)
	var data []byte
	if err == nil && ctx.Err() == nil {
		data = encodeEnvironment(global, cwd, env)
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	w.Header().Set("Content-Type", "application/json")
	var launch *modproto.LaunchError
	switch {
	case !a.environmentAvailable(ctx, id):
		environmentUnavailable(w, id)
	case !global && errors.Is(err, agent.ErrNotFound):
		api.WriteErr(w, http.StatusNotFound, modproto.CodeAgentNotFound, "agent not found")
	case errors.As(err, &launch):
		api.WriteErr(w, http.StatusUnprocessableEntity, modproto.CodeLaunchFailed, "could not prepare script environment")
	case data == nil:
		unavailable(w, "script environment")
	default:
		_, _ = w.Write(data)
	}
}

func encodeEnvironment(global bool, cwd string, env []string) []byte {
	if len(env) > modproto.MaxEnvironmentEntries || len(cwd) >= modproto.MaxEnvironmentBytes ||
		strings.ContainsRune(cwd, 0) || (global && cwd != "") || (!global && !filepath.IsAbs(cwd)) {
		return nil
	}
	size := len(cwd) + 1
	for _, kv := range env {
		if len(kv) >= modproto.MaxEnvironmentBytes-size || strings.ContainsRune(kv, 0) {
			return nil
		}
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" || slices.Contains(scriptproto.DaemonAccessEnv, name) {
			return nil
		}
		size += len(kv) + 1
	}
	raw := make([]byte, size)
	n := copy(raw, cwd) + 1
	for _, kv := range env {
		n += copy(raw[n:], kv) + 1
	}
	result := modproto.EnvironmentResponse{Data: base64.StdEncoding.EncodeToString(raw)}
	data, err := json.Marshal(map[string]any{"ok": true, "result": result})
	if err != nil || len(data) > modproto.MaxEnvironmentResponseBytes {
		return nil
	}
	return data
}
