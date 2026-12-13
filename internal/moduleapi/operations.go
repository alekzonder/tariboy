package moduleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/operations"
	"github.com/alekzonder/tariboy/internal/plugins"
)

const operationIOTimeout = 4 * time.Second

// StopOperations interrupts operation and Store leases and environment
// preparation before HTTP shutdown.
// Core operations keep running until the runner itself shuts down.
func (a *API) StopOperations() {
	a.stopOperations.Do(func() { close(a.operationsStopped) })
}

type operationLease struct {
	owner    <-chan struct{}
	handle   *operations.Handle
	commands chan operationCommand
	done     chan struct{}
}

type operationCommand struct {
	line   string
	finish *modproto.OperationFinishRequest
	ack    chan struct{}
}

func (a *API) operationsAvailable(w http.ResponseWriter) bool {
	select {
	case <-a.operationsStopped:
	case <-a.cfg.DaemonDone:
	default:
		if a.cfg.Operations != nil {
			return true
		}
	}
	unavailable(w, "operations")
	return false
}

func badOperation(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid operation request")
}

func (a *API) operationBody(w http.ResponseWriter, r *http.Request, id plugins.Identity, dst any, keys ...string) map[string]json.RawMessage {
	if !id.Bundled {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "operation writes require a bundled module")
		return nil
	}
	if !a.operationsAvailable(w) {
		return nil
	}
	return strictBody(w, r, dst, badOperation, keys...)
}

// Read to EOF under the limit, including any bytes after the first object.
func readBoundedJSON(w http.ResponseWriter, r *http.Request) []byte {
	return readJSONLimit(w, r, maxBodyBytes)
}

func readJSONLimit(w http.ResponseWriter, r *http.Request, limit int64) []byte {
	var data []byte
	var err error
	if r.Body != nil && r.ContentLength <= limit {
		data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	var tooLarge *http.MaxBytesError
	switch {
	case r.ContentLength > limit || errors.As(err, &tooLarge):
		api.WriteErr(w, http.StatusRequestEntityTooLarge, "too_large", "request body exceeds the size limit")
		return nil
	case err != nil || !utf8.Valid(data) || !json.Valid(data):
		api.WriteErr(w, http.StatusBadRequest, "bad_json", "request body is not valid JSON")
		return nil
	}
	_ = ctrl.SetReadDeadline(time.Time{})
	return data
}

// Retain the fields to distinguish absent, null and zero values.
func strictBody(w http.ResponseWriter, r *http.Request, dst any, bad func(http.ResponseWriter), keys ...string) map[string]json.RawMessage {
	data := readBoundedJSON(w, r)
	if data == nil {
		return nil
	}
	fields := operationFields(data, keys...)
	if fields == nil || json.Unmarshal(data, dst) != nil {
		bad(w)
		return nil
	}
	return fields
}

// Struct decoding folds key case and merges repeated objects. Check exact
// names and presence at each object level of the already valid JSON.
func operationFields(data []byte, keys ...string) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !slices.Contains(keys, key) || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || string(value) == "null" {
			return nil
		}
		fields[key] = value
	}
	return fields
}

func (a *API) postOperation(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	var req modproto.OperationCreateRequest
	if a.operationBody(w, r, id, &req, "kind", "initiator", "path", "source") == nil {
		return
	}
	path, source := strings.TrimSpace(req.Path), strings.TrimSpace(req.Source)
	if req.Kind != "workflow.build" || (path == "") == (source == "") {
		badOperation(w)
		return
	}
	key, target := "path", path
	if source != "" {
		key, target = "source", source
	}
	spec := operations.Spec{Kind: req.Kind, Title: "workflow build " + target, Initiator: req.Initiator, Params: map[string]string{key: target}}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	l := &operationLease{owner: id.Lifetime(), commands: make(chan operationCommand), done: make(chan struct{})}
	select {
	case <-l.owner:
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
		return
	case <-ctx.Done():
		return
	default:
	}
	if !a.operationsAvailable(w) {
		return
	}
	h, err := a.cfg.Operations.Start(spec, func(runner context.Context, log *operations.Log) (any, error) {
		return l.run(runner, ctx, a.operationsStopped, a.cfg.DaemonDone, log)
	})
	if err != nil {
		api.WriteError(w, a.cfg.Log, "start module operation", err)
		return
	}
	l.handle = h
	a.operationsMu.Lock()
	a.activeOperations[h.Record.ID] = l
	a.operationsMu.Unlock()
	defer func() {
		a.operationsMu.Lock()
		delete(a.activeOperations, h.Record.ID)
		a.operationsMu.Unlock()
	}()

	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	w.Header().Set("Content-Type", "application/json")
	result := modproto.OperationStarted{Operation: operations.View(h.Record)}
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}); err != nil || ctrl.Flush() != nil {
		cancel()
	} else {
		_ = ctrl.SetWriteDeadline(time.Time{})
	}
	// The opening response ends only after the runner has finished persistence.
	_, _ = h.Wait(context.Background())
	// net/http writes the final chunk after the handler returns.
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
}

func (l *operationLease) run(runner, lease context.Context, stop, daemonDone <-chan struct{}, log *operations.Log) (any, error) {
	defer close(l.done)
	lost := operations.Failure{Code: "module_unavailable", Message: "the module disconnected during the operation"}
	for {
		var cmd operationCommand
		select {
		case <-runner.Done():
		case <-stop:
		case <-daemonDone:
		case <-l.owner:
		case <-lease.Done():
		case cmd = <-l.commands:
		}
		// A send can race both lease loss and shutdown. Check shutdown last
		// because daemon cancellation can itself revoke the token.
		disconnected := false
		select {
		case <-l.owner:
			disconnected = true
		case <-lease.Done():
			disconnected = true
		default:
		}
		select {
		case <-runner.Done():
			return nil, operations.ErrInterrupted
		case <-stop:
			return nil, operations.ErrInterrupted
		case <-daemonDone:
			return nil, operations.ErrInterrupted
		default:
		}
		if disconnected {
			return nil, lost
		}
		if cmd.finish == nil {
			log.Printf("%s", cmd.line)
			cmd.ack <- struct{}{}
			continue
		}
		cmd.ack <- struct{}{}
		if f := cmd.finish.Failure; f != nil {
			return nil, operations.Failure{Code: f.Code, Message: f.Message}
		}
		return cmd.finish.WorkflowResult, nil
	}
}

func (l *operationLease) send(ctx context.Context, cmd operationCommand) bool {
	cmd.ack = make(chan struct{}, 1)
	select {
	case <-ctx.Done():
		return false
	case <-l.done:
		return false
	case l.commands <- cmd:
	}
	select {
	case <-ctx.Done():
		return false
	case <-cmd.ack:
		return true
	case <-l.done:
		// An accepted finish signals ack before closing done.
		return len(cmd.ack) != 0
	}
}

func (a *API) dispatchOperation(w http.ResponseWriter, r *http.Request, id plugins.Identity, cmd operationCommand) *operations.Handle {
	if !a.operationsAvailable(w) {
		return nil
	}
	n, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || n <= 0 {
		badOperation(w)
		return nil
	}
	a.operationsMu.Lock()
	l := a.activeOperations[n]
	a.operationsMu.Unlock()
	if l == nil || l.owner != id.Lifetime() || !l.send(r.Context(), cmd) {
		api.WriteErr(w, http.StatusNotFound, "not_found", "operation not found")
		return nil
	}
	return l.handle
}

func (a *API) postOperationLog(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	var req modproto.OperationAppendRequest
	fields := a.operationBody(w, r, id, &req, "line")
	if fields == nil {
		return
	}
	if fields["line"] == nil {
		badOperation(w)
		return
	}
	if h := a.dispatchOperation(w, r, id, operationCommand{line: req.Line}); h != nil {
		api.WriteOK(w, modproto.OperationAppendResponse{ID: h.Record.ID})
	}
}

func validFinish(req modproto.OperationFinishRequest, fields map[string]json.RawMessage) bool {
	if len(fields) != 1 {
		return false
	}
	if f := req.Failure; f != nil {
		return operationFields(fields["failure"], "code", "message") != nil &&
			strings.TrimSpace(f.Code) != "" && strings.TrimSpace(f.Message) != ""
	}
	v := req.WorkflowResult
	if v == nil || strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.Version) == "" || strings.TrimSpace(v.Digest) == "" || v.Tags == nil {
		return false
	}
	result := operationFields(fields["workflow_result"], "name", "version", "digest", "tags", "created")
	// encoding/json accepts null into []string elements as empty strings.
	var tags []*string
	return result["created"] != nil && json.Unmarshal(result["tags"], &tags) == nil && !slices.Contains(tags, nil)
}

func (a *API) postOperationFinish(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	var req modproto.OperationFinishRequest
	fields := a.operationBody(w, r, id, &req, "workflow_result", "failure")
	if fields == nil {
		return
	}
	if !validFinish(req, fields) {
		badOperation(w)
		return
	}
	h := a.dispatchOperation(w, r, id, operationCommand{finish: &req})
	if h == nil {
		return
	}
	_, waitErr := h.Wait(r.Context())
	if r.Context().Err() != nil {
		return
	}
	// Wait reports the callback's error. A failed UPDATE is logged by the runner.
	rec, ok, err := a.cfg.Operations.Store().Get(h.Record.ID)
	if err == nil && (!ok || !matchesOutcome(h.Record, rec, req, waitErr)) {
		err = errors.New("module operation outcome was not recorded")
	}
	if err != nil {
		api.WriteError(w, a.cfg.Log, "finish module operation", err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(operationIOTimeout))
	api.WriteOK(w, modproto.OperationStarted{Operation: operations.View(rec)})
}

func matchesOutcome(start, rec operations.Record, req modproto.OperationFinishRequest, waitErr error) bool {
	if rec.FinishedAt == "" || rec.Kind != start.Kind || rec.CreatedAt != start.CreatedAt || rec.Title != start.Title || rec.Initiator != start.Initiator || !maps.Equal(rec.Params, start.Params) {
		return false
	}
	if f := req.Failure; f != nil {
		var reported operations.Failure
		return errors.As(waitErr, &reported) && reported.Code == f.Code && reported.Message == f.Message &&
			rec.Status == operations.StatusFailed && rec.ErrorCode == f.Code && rec.ErrorMessage == f.Message && len(rec.Result) == 0
	}
	raw, err := json.Marshal(req.WorkflowResult)
	return waitErr == nil && err == nil && rec.Status == operations.StatusSucceeded && rec.ErrorCode == "" && rec.ErrorMessage == "" && bytes.Equal(rec.Result, raw)
}
