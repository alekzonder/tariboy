// Package api serves the registry over HTTP (unix socket by default).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/auditexport"
	"github.com/alekzonder/tariboy/internal/events"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/imageprovenance"
	"github.com/alekzonder/tariboy/internal/plugincaps"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/tasks"
	"github.com/alekzonder/tariboy/internal/teamportable"
	"github.com/alekzonder/tariboy/internal/tidy"
	"github.com/coder/websocket"
)

type Server struct {
	reg             *registry.Registry
	cctx            *registry.Ctx
	http            *http.Server
	webSrv          *http.Server // loopback web listener (nil until BindWeb)
	serveMu         sync.Mutex
	stopping        bool
	listeners       []net.Listener // every bound listener, closed by Shutdown
	events          events.Source
	plugins         http.Handler
	module          http.Handler
	support         SupportBundleSource
	tasks           tasks.EventSource
	taskActor       func() tasks.Actor
	externalPlugins plugincaps.ExternalResolver
	access          *slog.Logger
	gateway         atomic.Pointer[gatewayRef]
	rawLookupOnce   sync.Once
	rawLookup       *http.ServeMux // every raw route, for RouteTaken
}

func NewServer(reg *registry.Registry, cctx *registry.Ctx) *Server {
	s := &Server{reg: reg, cctx: cctx}
	s.http = NewHTTPServer(s.Handler())
	return s
}

// readHeaderTimeout bounds how long a client may take to send request headers;
// a variable so tests can shorten it.
var readHeaderTimeout = 10 * time.Second

// NewHTTPServer returns an http.Server with header and idle limits. It sets no
// ReadTimeout or WriteTimeout: SSE, websockets and terminals stay open for long.
func NewHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// SetEventSource installs the live-events source; when set, the streaming SSE
// route GET /api/agents/{name}/events is registered.
func (s *Server) SetEventSource(src events.Source) { s.events = src }

// SetPluginAPI installs the plugin-facing route POST /api/plugin/mail, called
// by plugins with their plugin-token over the daemon unix socket.
func (s *Server) SetPluginAPI(h http.Handler) { s.plugins = h }

// SetModuleAPI installs the module API, mounted at /api/module/v1/ for every
// method. It is reachable over the daemon unix socket with a module token; the
// path prefix is reserved for it whether or not it is installed.
func (s *Server) SetModuleAPI(h http.Handler) { s.module = h }

// SetAccessLog installs the logger that receives one line per API request
// (tariboyd.access.log). Without it, requests are not logged one by one.
func (s *Server) SetAccessLog(l *slog.Logger) { s.access = l }

func (s *Server) SetExternalPlugins(resolver plugincaps.ExternalResolver) {
	s.externalPlugins = resolver
}

func (s *Server) SetTasks(source tasks.EventSource, actor func() tasks.Actor) {
	s.tasks, s.taskActor = source, actor
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, c := range s.reg.Commands() {
		// A module command is served by the gateway through the catch-all
		// while its module is active, and is the plain 404 once it is gone.
		if c.HTTP == nil || c.Module != "" {
			continue
		}
		cmd := c // capture
		mux.HandleFunc(cmd.HTTP.Method+" "+cmd.HTTP.Path, func(w http.ResponseWriter, r *http.Request) {
			s.dispatch(cmd, w, r)
		})
	}
	for _, rt := range s.rawRoutes() {
		if rt.on {
			mux.HandleFunc(rt.pattern, rt.handler)
		}
	}
	// The daemon serves no UI: it is API + WS only, and the desktop app carries
	// the SPA. Every unmatched path — /api/* miss or not — is a JSON 404.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.serveGateway(w, r) {
			return
		}
		WriteErr(w, http.StatusNotFound, "not_found", "unknown route "+r.Method+" "+r.URL.Path)
	})
	return VersionHeader(s.accessLog(mux))
}

// rawRoute is a route the server serves outside the command registry. on
// tells whether its dependency is wired; RouteTaken reserves it either way.
type rawRoute struct {
	pattern string
	handler http.HandlerFunc
	on      bool
}

// rawRoutes lists every route the server can serve outside the registry.
func (s *Server) rawRoutes() []rawRoute {
	return []rawRoute{
		{"GET /api/agents/{name}/events", s.serveEvents, s.events != nil},
		{"GET /api/mail/ws", s.serveMail, s.events != nil},
		{"GET /api/agent-states/ws", s.serveAgentStates, s.events != nil},
		{"GET /api/operations/ws", s.serveOperations, s.events != nil},
		{"GET /api/operations/{id}/log/download", s.serveOperationLogDownload, s.cctx.Operations != nil},
		{"GET /api/agents/{name}/terminal", s.serveTerminal, true},
		{"GET /api/agents/{name}/audit-export", s.serveAuditExport, true},
		{"GET /api/agents/{name}/script-runs/{id}/download", s.serveScriptLogDownload, s.cctx.Scripts != nil},
		{"GET /api/images/{ref}/export", s.serveImageExport, true},
		{"POST /api/image-imports", s.serveImageImportPreview, true},
		{"POST /api/image-imports/{id}/apply", s.serveImageImportApply, true},
		{"GET /api/workflow-images/{name}/{tag}/export", s.serveWorkflowImageExport, true},
		{"POST /api/workflow-image-imports", s.serveWorkflowImageImport, true},
		{"GET /api/groups/{name}/export", s.serveTeamExport, true},
		{"POST /api/team-imports", s.serveTeamImportPreview, true},
		{"PUT /api/files/raw", s.serveFileUpload, true},
		{"GET /api/tasks/ws", s.serveTasks, s.tasks != nil},
		{"/api/module/v1/", func(w http.ResponseWriter, r *http.Request) { s.module.ServeHTTP(w, r) }, s.module != nil},
		{"POST /api/plugin/mail", func(w http.ResponseWriter, r *http.Request) { s.plugins.ServeHTTP(w, r) }, s.plugins != nil},
		{"GET /api/daemon/support-bundle", s.serveSupportBundle, s.support != nil},
		{"GET /api/help.json", func(w http.ResponseWriter, r *http.Request) { WriteOK(w, s.reg.Tree()) }, true},
		{"GET /api/openapi.json", func(w http.ResponseWriter, r *http.Request) { WriteOK(w, s.openapi()) }, true},
	}
}

func (s *Server) serveFileUpload(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if r.ContentLength > MaxFileUploadBytes {
		WriteErr(w, http.StatusRequestEntityTooLarge, "too_large", "file exceeds 1 GiB")
		return
	}
	result, err := SaveUploadedFile(s.cctx.BaseDir, r.URL.Query().Get("name"), r.Body, MaxFileUploadBytes)
	if err != nil {
		var userErr UserError
		if errors.As(err, &userErr) {
			status := userErr.Status
			if status == 0 {
				status = http.StatusBadRequest
			}
			WriteErr(w, status, userErr.Code, userErr.Msg)
			return
		}
		s.cctx.Log.Error("file upload failed", "err", err)
		WriteErr(w, http.StatusInternalServerError, "internal", "internal error, see daemon log")
		return
	}
	WriteOK(w, result)
}

func (s *Server) serveScriptLogDownload(w http.ResponseWriter, r *http.Request) {
	agentName, runID := r.PathValue("name"), r.PathValue("id")
	if !agent.ValidName(agentName) || runID == "" {
		WriteErr(w, http.StatusBadRequest, "bad_request", "invalid agent or script run")
		return
	}
	file, filename, err := s.cctx.Scripts.OpenScriptLog(agentName, runID)
	if err != nil {
		WriteErr(w, http.StatusNotFound, "not_found", "script run log not found")
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeAttachmentPart(filename)+`"`)
	_, _ = io.Copy(w, file)
}

func (s *Server) serveOperationLogDownload(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		WriteErr(w, http.StatusBadRequest, "bad_request", "invalid operation id")
		return
	}
	file, err := s.cctx.Operations.Store().OpenLog(id)
	if err != nil {
		WriteErr(w, http.StatusNotFound, "not_found", "operation log not found")
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="operation-`+strconv.FormatInt(id, 10)+`.log"`)
	_, _ = io.Copy(w, file)
}

func (s *Server) serveAuditExport(w http.ResponseWriter, r *http.Request) {
	agentName := r.PathValue("name")
	iteration := r.URL.Query().Get("iteration")
	if !agent.ValidName(agentName) || iteration != "" && !validAuditIterationID(iteration) {
		WriteErr(w, http.StatusBadRequest, "bad_request", "invalid agent or iteration")
		return
	}
	markdown := r.URL.Query().Get("format") == "markdown"
	agentsDir := filepath.Join(s.cctx.BaseDir, "agents")
	scope := iteration
	if scope == "" {
		scope = "all"
	}
	if markdown {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	} else {
		filename := safeAttachmentPart(agentName) + "-" + safeAttachmentPart(scope) + "-audit.zip"
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	}
	stream := &responseWriteTracker{ResponseWriter: w}
	var err error
	if markdown {
		err = auditexport.WriteMarkdown(r.Context(), stream, agentsDir, agentName, iteration)
	} else {
		err = auditexport.WriteZIP(r.Context(), stream, agentsDir, agentName, iteration)
	}
	if err != nil {
		if !stream.started {
			w.Header().Del("Content-Disposition")
			WriteErr(w, http.StatusInternalServerError, "audit_export_failed", "cannot build audit export")
		} else {
			s.cctx.Log.Error("audit export stream failed")
		}
	}
}

type responseWriteTracker struct {
	http.ResponseWriter
	started bool
}

func (w *responseWriteTracker) Write(body []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(body)
}

func (w *responseWriteTracker) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func validAuditIterationID(value string) bool {
	return value != "" && value != "." && value != ".." && len(value) <= 255 &&
		!strings.ContainsAny(value, "/\\\x00")
}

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

func (s *Server) teamPortableService() teamportable.Service {
	return teamportable.Service{StagingRoot: filepath.Join(s.cctx.BaseDir, "team-imports")}
}

func (s *Server) serveTeamExport(w http.ResponseWriter, r *http.Request) {
	command, ok := s.reg.Get("team.compose")
	if !ok {
		WriteErr(w, http.StatusNotImplemented, "unavailable", "team export unavailable")
		return
	}
	value, err := registry.Call(s.cctx, r.Context(), command, map[string]any{"name": r.PathValue("name")})
	if err != nil {
		WriteErr(w, http.StatusBadRequest, "team_export_failed", err.Error())
		return
	}
	// The command result is a typed struct; read its yaml field through its
	// JSON encoding, which the api package can decode without the type.
	var result struct {
		YAML string `json:"yaml"`
	}
	encoded, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(encoded, &result)
	}
	if err != nil {
		WriteErr(w, http.StatusInternalServerError, "internal", "cannot read team compose")
		return
	}
	yamlText := result.YAML
	temp, err := os.CreateTemp(s.cctx.BaseDir, ".team-export-*.tar.gz")
	if err != nil {
		WriteErr(w, http.StatusInternalServerError, "internal", "cannot stage export")
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := s.teamPortableService().Export(r.Context(), r.PathValue("name"), []byte(yamlText), temp); err != nil {
		temp.Close()
		WriteErr(w, http.StatusConflict, "team_not_exportable", err.Error())
		return
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		temp.Close()
		WriteErr(w, http.StatusInternalServerError, "internal", "cannot read export")
		return
	}
	defer temp.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="tariboy-team.tar.gz"`)
	_, _ = io.Copy(w, temp)
}

func (s *Server) serveTeamImportPreview(w http.ResponseWriter, r *http.Request) {
	const maxUpload = 256 << 20
	if r.ContentLength < 0 || r.ContentLength > maxUpload {
		WriteErr(w, http.StatusRequestEntityTooLarge, "archive_too_large", "team archive size is missing or exceeds 256 MiB")
		return
	}
	defer r.Body.Close()
	preview, err := s.teamPortableService().Preview(r.Context(), http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	if err != nil {
		WriteErr(w, http.StatusBadRequest, "bad_archive", err.Error())
		return
	}
	planner, ok := s.reg.Get("team.import.archive.plan")
	if !ok {
		tidy.RemoveAll(nil, preview.StagedDir)
		WriteErr(w, http.StatusInternalServerError, "internal", "team import planner unavailable")
		return
	}
	plan, err := registry.Call(s.cctx, r.Context(), planner, map[string]any{"id": preview.ImportID})
	if err != nil {
		tidy.RemoveAll(nil, preview.StagedDir)
		WriteErr(w, http.StatusBadRequest, "bad_compose", err.Error())
		return
	}
	WriteOK(w, plan)
}

func (s *Server) imagePortableService() imageportable.Service {
	return imageportable.Service{
		Provenance:      imageprovenance.Store{DB: s.cctx.Store.DB},
		StagingRoot:     filepath.Join(s.cctx.BaseDir, "image-imports"),
		BaseDir:         s.cctx.BaseDir,
		ExternalPlugins: s.externalPlugins,
	}
}

func (s *Server) serveImageExport(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	temp, err := os.CreateTemp(s.cctx.BaseDir, ".image-export-*.tar.gz")
	if err != nil {
		WriteErr(w, http.StatusInternalServerError, "internal", "cannot stage export")
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := s.imagePortableService().Export(r.Context(), ref, temp); err != nil {
		temp.Close()
		WriteErr(w, http.StatusNotFound, "image_not_exportable", err.Error())
		return
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		temp.Close()
		WriteErr(w, http.StatusInternalServerError, "internal", "cannot read export")
		return
	}
	defer temp.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="tariboy-image.tar.gz"`)
	_, _ = io.Copy(w, temp)
}

func (s *Server) serveImageImportApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref string `json:"ref"`
	}
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		WriteErr(w, http.StatusBadRequest, "bad_json", "request body is not valid JSON")
		return
	}
	result, err := s.imagePortableService().Apply(r.Context(), r.PathValue("id"), body.Ref)
	if err != nil {
		WriteErr(w, http.StatusConflict, "image_import_failed", err.Error())
		return
	}
	WriteOK(w, result)
}

func (s *Server) serveImageImportPreview(w http.ResponseWriter, r *http.Request) {
	const maxUpload = 64 << 20
	if r.ContentLength < 0 || r.ContentLength > maxUpload {
		WriteErr(w, http.StatusRequestEntityTooLarge, "archive_too_large", "image archive size is missing or exceeds 64 MiB")
		return
	}
	preview, err := s.imagePortableService().Preview(r.Context(), http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	if err != nil {
		WriteErr(w, http.StatusBadRequest, "bad_archive", err.Error())
		return
	}
	WriteOK(w, preview)
}

// rejectUntrustedOrigin answers 403 and returns true for a websocket upgrade
// that has no bearer token and comes from a browser page this daemon does not
// serve. The tokenless loopback listener relies on that browser Origin
// boundary. Authenticated federated sockets may legitimately come from another
// host, while non-browser clients commonly omit Origin entirely.
func rejectUntrustedOrigin(w http.ResponseWriter, r *http.Request) bool {
	if requestAuthenticated(r) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !isAllowedWebOrigin(origin) {
		WriteErr(w, http.StatusForbidden, "forbidden_origin", "websocket origin is not allowed")
		return true
	}
	return false
}

func (s *Server) serveTasks(w http.ResponseWriter, r *http.Request) {
	if rejectUntrustedOrigin(w, r) {
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := ws.CloseRead(r.Context())
	actor := tasks.CustomerActor("")
	if s.taskActor != nil {
		actor = s.taskActor()
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	wake, cancel := s.tasks.Subscribe()
	defer cancel()

	send := func() error {
		for {
			hints, reset, err := s.tasks.Replay(ctx, actor, after, 200)
			if err != nil {
				return err
			}
			if reset {
				if err := ws.Write(ctx, websocket.MessageText, mustJSON(tasks.EventHint{
					Type: "reset", Sequence: after,
				})); err != nil {
					return err
				}
			}
			for _, hint := range hints {
				if err := ws.Write(ctx, websocket.MessageText, mustJSON(hint)); err != nil {
					return err
				}
				after = hint.Sequence
			}
			if len(hints) < 200 {
				return nil
			}
		}
	}
	if err := send(); err != nil {
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok || send() != nil {
				return
			}
		case <-ping.C:
			pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := ws.Ping(pingCtx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func mustJSON(value any) []byte {
	raw, _ := json.Marshal(value)
	return raw
}

func wildcardNames(pattern string) []string {
	var out []string
	for _, seg := range strings.Split(pattern, "/") {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			// A trailing "{name...}" wildcard is exposed by ServeMux under the
			// bare name ("name"), so strip the "..." before the PathValue lookup.
			out = append(out, strings.TrimSuffix(seg[1:len(seg)-1], "..."))
		}
	}
	return out
}

// defaultMaxBodyBytes bounds a command's JSON body unless its route sets
// MaxBodyBytes.
const defaultMaxBodyBytes = 1 << 20

func (s *Server) dispatch(cmd registry.Command, w http.ResponseWriter, r *http.Request) {
	p, ok := RequestParams(cmd, w, r)
	if !ok {
		return
	}
	result, err := registry.Call(s.cctx, r.Context(), cmd, p)
	if err != nil {
		WriteError(w, s.cctx.Log, cmd.Path, err)
		return
	}
	WriteOK(w, result)
}

// RequestParams extracts the raw parameters of an HTTP command call: the query
// for GET and DELETE, the JSON body otherwise, and the path wildcards of the
// command's route over both. On a bad body it writes the answer and returns
// false.
func RequestParams(cmd registry.Command, w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	p := registry.Params{}
	if r.Method == http.MethodGet || r.Method == http.MethodDelete {
		for k, vs := range r.URL.Query() {
			if len(vs) > 0 {
				p[k] = vs[0]
			}
		}
	} else {
		limit := cmd.HTTP.MaxBodyBytes
		if limit <= 0 {
			limit = defaultMaxBodyBytes
		}
		// An empty body means "no params".
		if !DecodeJSONBody(w, r, limit, &p) {
			return nil, false
		}
		if p == nil { // a literal null body
			p = registry.Params{}
		}
	}
	for _, name := range wildcardNames(cmd.HTTP.Path) {
		if v := r.PathValue(name); v != "" {
			p[name] = v
		}
	}
	return p, true
}

// serveEvents streams live agent events as SSE. It is hand-written (not routed
// through the registry envelope, which buffers a JSON body), flushes per event,
// and returns when the client disconnects (r.Context().Done()). The subscriber
// is always unregistered via cancel so no hub goroutine or channel leaks.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteErr(w, http.StatusInternalServerError, "no_stream", "streaming unsupported")
		return
	}
	agent := r.PathValue("name")
	var types []string
	if t := r.URL.Query().Get("types"); t != "" {
		types = strings.Split(t, ",")
	}
	ch, cancel := s.events.Subscribe(agent, types)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(e)
			if err != nil {
				continue
			}
			// A "reset" event means the hub dropped events for this slow
			// subscriber; the client refetches instead of trusting the stream.
			frame := "id: " + strconv.FormatUint(e.Seq, 10) + "\nevent: " + e.Type + "\ndata: " + string(data) + "\n\n"
			if _, err := w.Write([]byte(frame)); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// queryInt returns the integer value of query parameter key, or def when it is
// absent or not a valid integer.
func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// terminalReadLimit is the largest browser-to-PTY frame, such as one paste.
// A larger frame closes the socket with "message too big".
const terminalReadLimit = 8 << 20

// serveTerminal bridges a browser websocket to the agent's live interactive
// shim PTY. Binary frames carry raw terminal bytes in both directions; a text
// frame {"cols":C,"rows":R} triggers a PTY resize. When no interactive
// iteration is running, Attach fails and the socket is closed with code 4404 so
// the frontend can distinguish "gone" from an ordinary close.
func (s *Server) serveTerminal(w http.ResponseWriter, r *http.Request) {
	if rejectUntrustedOrigin(w, r) {
		return
	}
	name := r.PathValue("name")
	cols, rows := queryInt(r, "cols", 80), queryInt(r, "rows", 24)

	conn, err := s.cctx.Control.Attach(name, cols, rows)
	if err != nil {
		// Accept then close so the client can distinguish confirmed absence
		// from a transient shim or transport failure.
		//
		// InsecureSkipVerify disables coder/websocket's default same-origin
		// check, which would break the federated /terminals page: a browser
		// on daemon A opens a terminal websocket to daemon B and Origin never
		// equals Host. A bearer-authenticated request is trusted by its token;
		// a tokenless one already passed rejectUntrustedOrigin above.
		if c, e := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}); e == nil {
			if errors.Is(err, registry.ErrNoTerminalSession) {
				c.Close(4404, "no interactive session")
			} else {
				c.Close(websocket.StatusInternalError, "terminal connection failed")
			}
		}
		return
	}
	defer conn.Close()

	// See the InsecureSkipVerify comment above.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	// Terminal input (paste, control sequences) must not be capped by the
	// library's default 32 KiB read limit, but a bounded limit keeps one frame
	// from growing daemon memory without end.
	ws.SetReadLimit(terminalReadLimit)
	ctx := r.Context()

	// PTY bytes → browser (binary frames).
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, rerr := conn.Read(buf)
			if n > 0 {
				if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					ws.Close(websocket.StatusNormalClosure, "eof")
				} else {
					ws.Close(websocket.StatusInternalError, "terminal connection failed")
				}
				return
			}
		}
	}()

	// browser → PTY: binary = raw bytes, text = resize control.
	for {
		typ, data, rerr := ws.Read(ctx)
		if rerr != nil {
			return
		}
		if typ == websocket.MessageText {
			var m struct{ Cols, Rows int }
			if json.Unmarshal(data, &m) == nil && m.Cols > 0 && m.Rows > 0 {
				tidy.Log(s.cctx.Log, "terminal resize failed", s.cctx.Control.Resize(name, m.Cols, m.Rows), "agent", name)
			}
			continue
		}
		if _, werr := conn.Write(data); werr != nil {
			return
		}
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// Unwrap exposes the underlying ResponseWriter so http.ResponseController (used
// by coder/websocket's Accept to hijack the connection) can reach the real
// Hijacker through the accessLog statusWriter wrapper.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Flush forwards to the underlying writer so the SSE handler, which runs inside
// the accessLog wrapper, can stream events instead of being buffered.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		dur := time.Since(start).Milliseconds()
		if s.access != nil {
			s.access.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", dur)
		}
		// WebSocket and SSE requests stay open by design, so their duration is
		// not a slow request.
		longLived := r.Header.Get("Upgrade") != "" || strings.Contains(r.Header.Get("Accept"), "text/event-stream")
		if sw.status >= 500 || (!longLived && time.Duration(dur)*time.Millisecond >= slowRequest) {
			s.cctx.Log.Warn("slow or failed http request", "method", r.Method, "path", r.URL.Path,
				"status", sw.status, "dur_ms", dur)
		}
	})
}

// slowRequest is the duration from which a request also goes to the
// application log. A variable so tests can lower it.
var slowRequest = 500 * time.Millisecond

func (s *Server) openapi() map[string]any {
	paths := map[string]any{}
	components := map[string]any{}
	for _, c := range s.reg.Commands() {
		if c.HTTP == nil {
			continue
		}
		for name, schema := range c.Schemas {
			components[name] = schema
		}
		entry, _ := paths[c.HTTP.Path].(map[string]any)
		if entry == nil {
			entry = map[string]any{}
		}
		operation := map[string]any{
			"summary":     c.Summary,
			"operationId": c.Path,
			"responses": map[string]any{
				"200":     map[string]any{"description": "Success", "content": map[string]any{"application/json": map[string]any{"schema": resultEnvelopeSchema(c.ResultSchema)}}},
				"default": map[string]any{"description": "Typed error", "content": map[string]any{"application/json": map[string]any{"schema": errorEnvelopeSchema()}}},
			},
		}
		parameters := []any{}
		argsByName := map[string]registry.Arg{}
		for _, arg := range c.Args {
			argsByName[arg.Name] = arg
		}
		pathNames := map[string]bool{}
		for _, name := range wildcardNames(c.HTTP.Path) {
			pathNames[name] = true
			schema := map[string]any{"type": "string"}
			if arg, ok := argsByName[name]; ok {
				schema = openAPIArgSchema(arg)
			}
			parameters = append(parameters, map[string]any{"name": name, "in": "path", "required": true, "schema": schema})
		}
		if c.HTTP.Method == http.MethodGet || c.HTTP.Method == http.MethodDelete {
			for _, arg := range c.Args {
				if !pathNames[arg.Name] {
					parameters = append(parameters, map[string]any{"name": arg.Name, "in": "query", "required": arg.Required, "schema": openAPIArgSchema(arg)})
				}
			}
		}
		if len(parameters) != 0 {
			operation["parameters"] = parameters
		}
		if c.HTTP.Method != http.MethodGet && c.HTTP.Method != http.MethodDelete {
			properties := map[string]any{}
			required := []string{}
			for _, arg := range c.Args {
				if pathNames[arg.Name] {
					continue
				}
				properties[arg.Name] = openAPIArgSchema(arg)
				if arg.Required {
					required = append(required, arg.Name)
				}
			}
			schema := map[string]any{"type": "object", "properties": properties}
			if len(required) != 0 {
				schema["required"] = required
			}
			operation["requestBody"] = map[string]any{"required": len(required) != 0, "content": map[string]any{"application/json": map[string]any{"schema": schema}}}
		}
		entry[toLowerMethod(c.HTTP.Method)] = operation
		paths[c.HTTP.Path] = entry
	}
	return map[string]any{
		"openapi":    "3.0.3",
		"info":       map[string]any{"title": "tariboyd", "version": s.cctx.Version},
		"paths":      paths,
		"components": map[string]any{"schemas": components},
	}
}

func openAPIArgSchema(arg registry.Arg) map[string]any {
	if arg.Schema != nil {
		return arg.Schema
	}
	typ := "string"
	if arg.Type == registry.Bool {
		typ = "boolean"
	} else if arg.Type == registry.Int {
		typ = "integer"
	}
	if arg.Repeatable {
		return map[string]any{"type": "array", "items": map[string]any{"type": typ}, "description": arg.Help}
	}
	return map[string]any{"type": typ, "description": arg.Help}
}

func resultEnvelopeSchema(result map[string]any) map[string]any {
	if result == nil {
		result = map[string]any{}
	}
	return map[string]any{"type": "object", "required": []string{"ok", "result"}, "properties": map[string]any{"ok": map[string]any{"type": "boolean"}, "result": result}}
}
func errorEnvelopeSchema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"ok", "error"}, "properties": map[string]any{"ok": map[string]any{"type": "boolean"}, "error": map[string]any{"type": "object", "required": []string{"code", "message"}, "properties": map[string]any{"code": map[string]any{"type": "string"}, "message": map[string]any{"type": "string"}, "details": map[string]any{"type": "object", "description": "May include current_revision and current state for revision_conflict"}}}}}
}

func toLowerMethod(m string) string {
	b := []byte(m)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

func (s *Server) ServeUnix(sock string) error {
	serve, err := s.BindUnix(sock)
	if err != nil {
		return err
	}
	return serve()
}

// BindUnix binds the unix socket and returns the function that serves it. The
// socket accepts connections (into its backlog) as soon as BindUnix returns.
func (s *Server) BindUnix(sock string) (func() error, error) {
	// Rebuild the handler so a SetEventSource that ran after NewServer (which
	// cached a handler built without the SSE route) takes effect.
	handler := s.Handler()
	tidy.Remove(s.cctx.Log, sock) // stale socket from a previous run
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return s.bound(s.http, handler, ln), nil
}

// bound records ln so Shutdown closes it even if it is never served, and
// returns the function that serves it on hs with handler.
func (s *Server) bound(hs *http.Server, handler http.Handler, ln net.Listener) func() error {
	s.serveMu.Lock()
	s.listeners = append(s.listeners, ln)
	s.serveMu.Unlock()
	return func() error {
		s.serveMu.Lock()
		if s.stopping {
			s.serveMu.Unlock()
			tidy.Close(nil, ln)
			return nil
		}
		hs.Handler = handler
		s.serveMu.Unlock()
		err := hs.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// corsMiddleware adds permissive-but-scoped CORS headers so a browser SPA served
// from one daemon's origin can call THIS daemon cross-origin, and answers a
// preflight OPTIONS with 204 BEFORE auth (a preflight carries no Authorization
// header, so it must short-circuit ahead of AuthMiddleware). It is applied ONLY
// by ServeTCP — the loopback web listener (ServeWeb) and the unix socket
// (ServeUnix) never get CORS, so their private posture is unchanged. `*` does not
// weaken the boundary: the TCP listener still requires a valid bearer
// (AuthMiddleware), and no cookies are used (bearer header, not credentials mode),
// so a wildcard origin is legal and safe.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ServeTCP(addr, authToken string) error {
	serve, err := s.BindTCP(addr, authToken)
	if err != nil {
		return err
	}
	return serve()
}

// BindTCP binds the bearer-authenticated TCP listener and returns the function
// that serves it.
func (s *Server) BindTCP(addr, authToken string) (func() error, error) {
	handler := corsMiddleware(AuthMiddleware(authToken, s.Handler()))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return s.bound(s.http, handler, ln), nil
}

// isLoopbackWebHost reports whether the Host header names a loopback host the
// HTTP API listener may answer on, regardless of port. DNS-rebinding is
// defeated by the hostname check alone (an attacker's evil.com never resolves
// to "localhost" or a loopback IP in the header), so the local port a browser,
// SSH tunnel, or port-forward exposes is irrelevant and any port is accepted.
func isLoopbackWebHost(hostHeader string) bool {
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	} else {
		// No port present: strip IPv6 brackets if any ("[::1]" -> "::1").
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// webHostMiddleware rejects any request whose Host header is not a loopback
// host. This is defense-in-depth against DNS-rebinding on the unauthenticated
// loopback HTTP API listener: a browser pointed at http://evil.com:PORT
// (evil.com resolving to 127.0.0.1) sends Host: evil.com:PORT and is refused
// with 421, while 127.0.0.1 / localhost / ::1 on any port are allowed. It is
// NOT authentication — the loopback trust model is unchanged.
func webHostMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackWebHost(r.Host) {
			WriteErr(w, http.StatusMisdirectedRequest, "bad_host",
				"host "+r.Host+" is not an allowed loopback host for the HTTP API listener")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackOrigin reports whether an Origin header names a loopback host over
// plain http on any port ("http://localhost:9993", "http://127.0.0.1:9990",
// "http://[::1]:9990"). Anything else — a remote site, https, the "null" origin
// of a sandboxed/file:// document — is not loopback.
func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return false
	}
	return isLoopbackWebHost(u.Host)
}

// desktopOrigin is the origin of the bundled SPA inside the macOS Tauri app.
// Tauri v2 serves the frontend from its own custom protocol, and the webview
// sends exactly this string. It is matched literally — no prefix or suffix
// matching — so no other host can borrow it.
const desktopOrigin = "tauri://localhost"

// androidOrigin is the origin of the same SPA inside the Android Tauri app,
// which reaches this listener through a port the user forwards to the phone.
// Browsers resolve *.localhost to loopback, so a page with this origin is the
// app's WebView or a loopback port-80 server, and http://localhost (port 80)
// is already allowed. Matched literally, like desktopOrigin.
const androidOrigin = "http://tauri.localhost"

// isAllowedWebOrigin reports whether the unauthenticated loopback web listener
// may echo an Origin back. Three callers are legitimate: another daemon's SPA
// on some localhost port (the port-forward case), the desktop app, and the
// Android app.
func isAllowedWebOrigin(origin string) bool {
	return origin == desktopOrigin || origin == androidOrigin || isLoopbackOrigin(origin)
}

// webCORSMiddleware lets a browser SPA served by one daemon's web listener call
// ANOTHER daemon's web listener, which is the normal shape once several daemons
// are port-forwarded to different localhost ports (UI on :9990 fetching :9993).
// It also lets the bundled SPA inside the macOS Tauri desktop app (origin
// tauri://localhost) call the loopback listener directly, since EventSource
// cannot be routed around CORS the way fetch can. Unlike corsMiddleware
// (ServeTCP) it never answers `*`: the web listener has no bearer auth, so it
// echoes back ONLY these explicitly allowed origins. A page on evil.com sends
// Origin: http://evil.com, gets no ACAO, and the browser blocks the read — the
// loopback trust model is unchanged, and this composes with the Host-header
// check that already defeats DNS-rebinding. Preflight OPTIONS is answered 204
// here so it never reaches a route that would 404/405 it.
func webCORSMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		allowed := origin != "" && isAllowedWebOrigin(origin)
		if allowed {
			// Vary: Origin — the response body is origin-independent but this
			// header is not, so caches must key on it.
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ServeWeb binds a loopback TCP listener serving the same Handler() (JSON API +
// websockets, no UI) with NO bearer auth, guarded by a Host-header allowlist
// (defense-in-depth against DNS-rebinding) and loopback-only CORS. The caller
// (daemon.Run) validates addr is loopback before calling this.
func (s *Server) ServeWeb(addr string) error {
	serve, err := s.BindWeb(addr)
	if err != nil {
		return err
	}
	return serve()
}

// BindWeb binds the loopback web listener and returns the function that serves
// it. See ServeWeb.
func (s *Server) BindWeb(addr string) (func() error, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	// Host check outermost: a request with a non-loopback Host is refused 421
	// before CORS ever labels it, preflight included.
	handler := webHostMiddleware(webCORSMiddleware(s.Handler()))
	webSrv := NewHTTPServer(nil)
	s.serveMu.Lock()
	s.webSrv = webSrv
	s.serveMu.Unlock()
	return s.bound(webSrv, handler, ln), nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.serveMu.Lock()
	s.stopping = true
	webSrv := s.webSrv
	listeners := s.listeners
	s.serveMu.Unlock()
	if webSrv != nil {
		tidy.Log(s.cctx.Log, "web server shutdown failed", webSrv.Shutdown(ctx))
	}
	err := s.http.Shutdown(ctx)
	// http.Server.Shutdown closes only the listeners it serves; also release
	// the ones bound but never served. Closing after Shutdown makes a Serve
	// that is still starting see ErrServerClosed, not a closed listener.
	for _, ln := range listeners {
		tidy.Close(nil, ln)
	}
	return err
}
