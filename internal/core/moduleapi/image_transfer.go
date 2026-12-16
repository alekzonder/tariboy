package moduleapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	imageMediaType       = "application/octet-stream"
	imageTransferTimeout = 30 * time.Second
)

func badImageTransfer(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid image transfer")
}

func (a *API) guardPrivate(rt route) http.HandlerFunc {
	timeout, what, bad := imageTransferTimeout, "image transfer", badImageTransfer
	owner := "Stores"
	switch rt.permission {
	case modproto.PermSchedulerCallbacks:
		owner = "Scheduler"
		timeout, what, bad = operationIOTimeout, "Scheduler callback", badSchedulerCallback
	case modproto.PermTelegramCallbacks:
		owner = "Telegram"
		timeout, what, bad = operationIOTimeout, "Telegram command", badTelegramCommand
	case modproto.PermStoresCallbacks:
		timeout, what, bad = operationIOTimeout, "Store callback", badStoreCallback
	case modproto.PermComposeCallbacks:
		owner = "Compose"
		timeout, what, bad = operationIOTimeout, "Compose callback", badComposeCallback
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// Even an early refusal can cause net/http to drain a request body.
		ctrl := http.NewResponseController(w)
		deadline := time.Now().Add(timeout)
		_ = ctrl.SetReadDeadline(deadline)
		_ = ctrl.SetWriteDeadline(deadline)
		if r.Context().Value(privateListenerKey{}) != true {
			api.WriteErr(w, http.StatusNotFound, "not_found", "unknown module API route "+r.Method+" "+r.URL.Path)
			return
		}
		id, ok := a.authenticate(w, r, rt.permission)
		if !ok {
			return
		}
		if id.Name != strings.ToLower(owner) || !id.TrustedModule() {
			api.WriteErr(w, http.StatusForbidden, "forbidden", what+" requires trusted "+owner)
			return
		}
		if !a.callbackAvailable(r, id, rt) {
			unavailable(w, what)
			return
		}
		if !validCallbackMedia(r, rt) {
			bad(w)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		life := &callbackContext{ctx, cancel, id.Lifetime(), a.operationsStopped, a.cfg.DaemonDone}
		// A tool accepted by the gateway drains under its own request and
		// token lifetime, even when shutdown starts while it is building.
		if _, tool := rt.request.(modproto.AgentImageBuildRequest); tool && a.cfg.HasActiveTools != nil && a.cfg.HasActiveTools(id) {
			life.stopped, life.daemonDone = nil, nil
		}
		go life.watch()
		rt.handler(a, w, r.WithContext(life), id)
	}
}

func (a *API) callbackAvailable(r *http.Request, id plugins.Identity, rt route) bool {
	if rt.permission == modproto.PermSchedulerCallbacks {
		return a.cfg.Reader != nil && !a.stopping(r)
	}
	if rt.permission == modproto.PermTelegramCallbacks {
		return a.cfg.TelegramCommand != nil && !a.stopping(r)
	}
	if rt.permission == modproto.PermComposeCallbacks {
		if strings.HasPrefix(rt.path, "compose/team/") {
			return a.cfg.TeamCallbacks != nil && !a.stopping(r)
		}
		return a.cfg.SetupCallbacks != nil && !a.stopping(r)
	}
	if rt.permission == modproto.PermImagesPortable {
		return a.cfg.ImageArtifacts != nil && !a.stopping(r)
	}
	if _, tool := rt.request.(modproto.AgentImageBuildRequest); tool {
		return a.cfg.StoreCallbacks != nil && a.toolCallbackAllowed(r, id)
	}
	return a.cfg.StoreCallbacks != nil && !a.stopping(r)
}

func validCallbackMedia(r *http.Request, rt route) bool {
	media := "application/json"
	if _, binary := rt.request.(imageTransferFrame); binary {
		media = imageMediaType
	}
	encoding := r.Header.Values("Content-Encoding")
	return len(r.Header.Values("Content-Type")) == 1 && r.Header.Get("Content-Type") == media &&
		(len(encoding) == 0 || len(encoding) == 1 && encoding[0] == "identity")
}

// Wake waits on Done and check the same signals synchronously in Err. A
// provider can acquire the image lock before the watcher is scheduled.
type callbackContext struct {
	context.Context
	cancel                     context.CancelFunc
	token, stopped, daemonDone <-chan struct{}
}

func (c *callbackContext) watch() {
	select {
	case <-c.Done():
		return
	case <-c.token:
	case <-c.stopped:
	case <-c.daemonDone:
	}
	c.cancel()
}

func (c *callbackContext) Err() error {
	select {
	case <-c.token:
	case <-c.stopped:
	case <-c.daemonDone:
	default:
		return c.Context.Err()
	}
	c.cancel()
	return c.Context.Err()
}

// Recheck synchronously at upload and response boundaries. The cancellation
// watcher may not have run yet, even if the token has already been replaced.
func (a *API) transferLive(w http.ResponseWriter, r *http.Request, id plugins.Identity) bool {
	if _, err := a.liveIdentity(r, id); err != nil {
		api.WriteError(w, a.cfg.Log, "image transfer", err)
		return false
	}
	if a.stopping(r) {
		unavailable(w, "image transfer")
		return false
	}
	return true
}

// Preserve the packaging service's public errors within the service envelope limit.
func (a *API) imageError(w http.ResponseWriter, err error, status int, code string) {
	var service *modproto.ServiceError
	if !errors.As(err, &service) {
		service = &modproto.ServiceError{Status: status, Code: code, Msg: err.Error()}
	}
	a.writeReadError(w, service)
}

func (a *API) postImageExport(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	var req modproto.ImageExportRequest
	if strictBody(w, r, &req, badImageTransfer, "ref") == nil || !a.transferLive(w, r, id) {
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	artifact, body, err := a.cfg.ImageArtifacts.OpenImageArtifact(r.Context(), req.Ref)
	if body != nil {
		defer body.Close()
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(imageTransferTimeout))
	if !a.transferLive(w, r, id) {
		return
	}
	if err != nil {
		a.imageError(w, err, http.StatusNotFound, "image_not_exportable")
		return
	}
	header, err := modproto.ImageTransferHeader(artifact, nil)
	if err != nil || body == nil {
		api.WriteError(w, a.cfg.Log, "image export", errors.New("invalid image export stream"))
		return
	}
	w.Header().Set("Content-Type", imageMediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(header))+artifact.Size, 10))
	if _, err = w.Write(header); err != nil {
		panic(http.ErrAbortHandler)
	}
	// Never append a JSON error to a partial binary response.
	stream := &imageStream{ctx: r.Context(), reader: body, remaining: artifact.Size}
	if n, err := io.Copy(w, stream); err != nil || n != artifact.Size {
		panic(http.ErrAbortHandler)
	}
}

func (a *API) postImageValidate(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	a.uploadImage(w, r, id, false)
}

func (a *API) postImageApply(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	a.uploadImage(w, r, id, true)
}

func (a *API) uploadImage(w http.ResponseWriter, r *http.Request, id plugins.Identity, apply bool) {
	artifact, target, err := modproto.ReadImageTransferHeader(r.Body, r.ContentLength, apply)
	if !a.transferLive(w, r, id) {
		return
	}
	if err != nil {
		badImageTransfer(w)
		return
	}
	ctrl := http.NewResponseController(w)
	// The provider reads and verifies the archive before locking. End the
	// network deadlines at that boundary, without making a second copy.
	body := &imageStream{ctx: r.Context(), reader: r.Body, remaining: artifact.Size, finish: func() error {
		_ = ctrl.SetReadDeadline(time.Time{})
		_ = ctrl.SetWriteDeadline(time.Time{})
		_, err := a.liveIdentity(r, id)
		return err
	}}
	var result any = modproto.ImageValidationResult{Valid: true}
	if apply {
		result, err = a.cfg.ImageArtifacts.InstallImageArtifact(r.Context(), artifact, target, body)
	} else {
		err = a.cfg.ImageArtifacts.ValidateImageArtifact(r.Context(), artifact, body)
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	// A successful install is already committed. Never report a refusal
	// just because the token was revoked before the acknowledgement.
	if (!apply || err != nil) && !a.transferLive(w, r, id) {
		return
	}
	switch {
	case body.invalid || err == nil && body.remaining != 0:
		badImageTransfer(w)
	case err == nil:
		api.WriteOK(w, result)
	case apply:
		a.imageError(w, err, http.StatusConflict, "image_import_failed")
	default:
		a.imageError(w, err, http.StatusBadRequest, "bad_archive")
	}
}

type imageStream struct {
	ctx       context.Context
	reader    io.Reader
	remaining int64
	finish    func() error
	invalid   bool
}

func (b *imageStream) Read(buf []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.EOF
	}
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.reader.Read(buf)
	b.remaining -= int64(n)
	if b.remaining == 0 && err == nil {
		// Confirm EOF before returning the final bytes, including to a
		// provider that reads exactly Size bytes.
		var extra [1]byte
		_, err = io.ReadFull(b.reader, extra[:])
	}
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if err == io.EOF && b.remaining == 0 {
		if b.finish != nil {
			if err := b.finish(); err != nil {
				return 0, err
			}
		}
		return n, io.EOF
	}
	if b.remaining <= 0 || err != nil {
		b.invalid = true
		return 0, io.ErrUnexpectedEOF
	}
	return n, nil
}
