// Package stores serves private build sources on the Stores module socket.
package stores

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

const sourceIOTimeout = 30 * time.Second

type sourceServer struct {
	catalog    *stores.Catalog
	pluginsDir string

	mu     sync.Mutex
	active *heldSource
}

type heldSource struct {
	id      string
	ctx     context.Context
	confirm chan struct{}
	ready   bool
}

// SourceRoutes supplies modkit.Module.Routes for a catalog and an absolute
// plugins directory. The private routes have no manifest entries.
func SourceRoutes(catalog *stores.Catalog, pluginsDir string) func(*http.ServeMux) {
	s := &sourceServer{catalog: catalog, pluginsDir: pluginsDir}
	return registerSourceRoutes(s.handle)
}

func registerSourceRoutes(handler http.HandlerFunc) func(*http.ServeMux) {
	return func(mux *http.ServeMux) {
		for _, path := range []string{storeproto.OpenPath, storeproto.ConfirmPath, storeproto.CheckPath} {
			mux.HandleFunc("POST "+path, handler)
		}
	}
}

func (s *sourceServer) handle(w http.ResponseWriter, r *http.Request) {
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Now().Add(sourceIOTimeout))
	_ = ctrl.SetWriteDeadline(time.Now().Add(sourceIOTimeout))
	if callers := r.Header.Values(modproto.HeaderCaller); len(callers) != 1 || callers[0] != "core" {
		modkit.WriteError(w, modkit.Error{Status: 403, Code: "forbidden", Msg: "Store sources require core"})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, modproto.MaxServiceRequestBody))
	_ = ctrl.SetWriteDeadline(time.Now().Add(sourceIOTimeout))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		modkit.WriteError(w, modkit.Error{Status: 413, Code: "too_large", Msg: "request body exceeds the size limit"})
		return
	}
	if err != nil {
		badSourceRequest(w)
		return
	}
	_ = ctrl.SetReadDeadline(time.Time{})
	if r.URL.Path == storeproto.OpenPath {
		req, err := storeproto.DecodeOpenRequest(raw)
		if err != nil {
			badSourceRequest(w)
			return
		}
		s.open(w, r.Context(), req)
		return
	}
	var id storeproto.SourceID
	if json.Unmarshal(raw, &id) != nil {
		badSourceRequest(w)
		return
	}
	if !s.control(r.Context(), id.ID, r.URL.Path) {
		modkit.WriteError(w, modkit.Error{Status: 404, Code: "not_found", Msg: "Store source unavailable"})
		return
	}
	modkit.WriteOK(w, id)
}

func badSourceRequest(w http.ResponseWriter) {
	modkit.WriteError(w, modkit.Error{Status: 400, Code: "bad_request", Msg: "invalid Store source request"})
}

func (s *sourceServer) control(ctx context.Context, id, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.active
	if h == nil || h.id != id || h.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	if path == storeproto.CheckPath {
		return h.ready
	}
	if h.confirm == nil {
		return false
	}
	close(h.confirm)
	h.confirm = nil
	return true
}

func (s *sourceServer) acquire(ctx context.Context, req storeproto.OpenRequest) (*stores.ImageSource, string, func(), error) {
	if req.Kind == storeproto.KindWorkflow {
		workflow, release, err := s.catalog.PrepareWorkflowBuildContext(ctx, req.Selector, 10*time.Second)
		return nil, workflow.Path, release, err
	}
	image, err := s.catalog.OpenImageSource(ctx, req.Selector, req.Kind == storeproto.KindAuto)
	if err != nil {
		return nil, "", nil, err
	}
	return image, "", image.Close, nil
}

func (s *sourceServer) open(w http.ResponseWriter, parent context.Context, req storeproto.OpenRequest) {
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	defer func() { _ = ctrl.SetWriteDeadline(time.Now().Add(sourceIOTimeout)) }()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	h := &heldSource{id: rand.Text(), ctx: ctx}
	image, path, release, err := s.acquire(ctx, req)
	if err != nil {
		_ = ctrl.SetWriteDeadline(time.Now().Add(sourceIOTimeout))
		modkit.WriteError(w, sourceError(err))
		return
	}
	defer release()
	if ctx.Err() != nil {
		return
	}
	if image != nil {
		h.confirm = make(chan struct{})
	}

	// The catalog lock serializes openings. Drop the ID before unlocking,
	// and never hold mu during installation or socket I/O.
	confirm := h.confirm
	s.mu.Lock()
	s.active = h
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active = nil
		s.mu.Unlock()
	}()
	stream := &sourceStream{w: w, ctx: ctx, cancel: cancel, id: h.id, kind: req.Kind}
	w.Header().Set("Content-Type", storeproto.StreamContentType)
	if image != nil {
		path, err = stream.prepare(image, s.pluginsDir, confirm)
		if err != nil {
			return
		}
	}
	s.mu.Lock()
	h.ready = true
	s.mu.Unlock()
	if stream.send(storeproto.SourceEvent{Event: storeproto.EventReady, Path: path}) == nil {
		<-ctx.Done()
	}
}

func sourceError(err error) modkit.Error {
	status, code := stores.ClassifyError(err)
	if code != "" {
		msg := err.Error()
		if len(msg) <= modproto.MaxServiceErrorBody && utf8.ValidString(msg) {
			// Leave room for the error envelope or event, including its ID.
			if encoded, _ := json.Marshal(msg); len(encoded)+256 <= modproto.MaxServiceErrorBody {
				return modkit.Error{Status: status, Code: code, Msg: msg}
			}
		}
	}
	return modkit.Error{Status: 500, Code: "internal", Msg: "internal error"}
}

type sourceStream struct {
	w        http.ResponseWriter
	ctx      context.Context
	cancel   context.CancelFunc
	id, kind string
}

func (s *sourceStream) prepare(image *stores.ImageSource, pluginsDir string, confirm <-chan struct{}) (string, error) {
	err := s.send(storeproto.SourceEvent{
		Event: storeproto.EventPreflight, Name: image.Name, Path: image.Path, SourcePath: image.SourcePath,
		Commit: image.Commit, LockDigest: image.LockDigest,
	})
	if err != nil {
		return "", err
	}
	select {
	case <-s.ctx.Done():
		return "", s.ctx.Err()
	case <-confirm:
	}
	path, err := image.Prepare(s.ctx, pluginsDir, s)
	if err != nil && s.ctx.Err() == nil {
		e := sourceError(err)
		_ = s.send(storeproto.SourceEvent{Event: storeproto.EventError, Status: e.Status, Code: e.Code, Message: e.Msg})
	}
	return path, err
}

func (s *sourceStream) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), storeproto.MaxLogBytes)]
		if err := s.send(storeproto.SourceEvent{Event: storeproto.EventLog, Data: chunk}); err != nil {
			// Some progress messages ignore Write errors. Stop Prepare too.
			s.cancel()
			return n, err
		}
		n += len(chunk)
		p = p[len(chunk):]
	}
	return n, nil
}

func (s *sourceStream) send(event storeproto.SourceEvent) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	event.ID = s.id
	line, err := storeproto.EncodeEvent(s.kind, event)
	if err != nil {
		return err
	}
	ctrl := http.NewResponseController(s.w)
	_ = ctrl.SetWriteDeadline(time.Now().Add(sourceIOTimeout))
	defer ctrl.SetWriteDeadline(time.Time{})
	if _, err := s.w.Write(line); err != nil {
		return err
	}
	return ctrl.Flush()
}
