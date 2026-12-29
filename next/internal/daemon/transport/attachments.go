package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const maxUploadBody = 50<<20 + 64<<10

var errAttachmentMedia = errors.New("unsupported attachment media type")

func (s *Server) serveAttachments(w http.ResponseWriter, q *http.Request, principal string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if q.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		attachmentError(w, 405, "method_not_allowed")
		return
	}
	if q.URL.RawQuery != "" || q.Header.Get("Content-Encoding") != "" {
		attachmentError(w, 400, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(q.Context(), 5*time.Minute)
	defer cancel()
	if s.access.Kind == Public || s.access.Kind == Legacy {
		go expire(ctx, cancel, func() bool { return rpckit.Authorized(ctx) })
	}
	// Interrupt a stalled body read on revocation or daemon shutdown.
	controller := http.NewResponseController(w)
	deadline, _ := ctx.Deadline()
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = controller.SetReadDeadline(time.Now())
		close(done)
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	q.Body = http.MaxBytesReader(w, q.Body, maxUploadBody)
	result, err := s.attachmentRequest(q.WithContext(ctx), principal)
	if !rpckit.Authorized(ctx) {
		attachmentError(w, 403, "access_denied")
		return
	}
	if err != nil {
		status, code := attachmentStatus(err)
		attachmentError(w, status, code)
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}

func attachmentError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code string `json:"code"`
	}{code})
}

func attachmentStatus(err error) (int, string) {
	switch {
	case errors.Is(err, core.ErrAttachmentInvalid):
		return 400, "invalid_attachment"
	case errors.Is(err, core.ErrAttachmentDenied):
		return 403, "access_denied"
	case errors.Is(err, core.ErrAttachmentNotFound):
		return 404, "thread_not_found"
	case errors.Is(err, core.ErrAttachmentConflict):
		return 409, "target_changed"
	case errors.Is(err, core.ErrAttachmentLimit), errors.Is(err, multipart.ErrMessageTooLarge):
		return 413, "too_large"
	case errors.Is(err, errAttachmentMedia):
		return 415, "unsupported_media_type"
	case errors.Is(err, core.ErrAttachmentBusy):
		return 429, "busy"
	case errors.Is(err, core.ErrAttachmentQuota), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return 507, "insufficient_storage"
	default:
		return 500, "attachment_failed"
	}
}

func readAttachmentJSON(in io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(in, 8193))
	if len(data) > 8192 {
		return core.ErrAttachmentLimit
	}
	if err != nil || !utf8.Valid(data) {
		return core.ErrAttachmentInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return core.ErrAttachmentInvalid
	}
	return nil
}

func (s *Server) attachmentRequest(q *http.Request, principal string) (any, error) {
	kind, _, _ := mime.ParseMediaType(q.Header.Get("Content-Type"))
	if q.URL.Path == "/thread-attachments/info" {
		if kind != "application/json" {
			return nil, errAttachmentMedia
		}
		var in struct {
			ThreadID string   `json:"thread_id"`
			BatchIDs []string `json:"batch_ids"`
		}
		if err := readAttachmentJSON(q.Body, &in); err != nil {
			return nil, err
		}
		if in.ThreadID == "" || len(in.BatchIDs) == 0 || len(in.BatchIDs) > 20 {
			return nil, core.ErrAttachmentInvalid
		}
		batches, err := s.attachments.AttachmentInfo(q.Context(), in.ThreadID, in.BatchIDs)
		if batches == nil {
			batches = []core.AttachmentBatch{}
		}
		return struct {
			Batches []core.AttachmentBatch `json:"batches"`
		}{batches}, err
	}
	if kind != "multipart/form-data" {
		return nil, errAttachmentMedia
	}
	if q.ContentLength > maxUploadBody {
		return nil, core.ErrAttachmentLimit
	}
	reader, err := q.MultipartReader()
	if err != nil {
		return nil, core.ErrAttachmentInvalid
	}
	meta, err := s.readMetadata(reader, principal)
	if err != nil {
		return nil, err
	}
	return s.attachments.UploadAttachments(q.Context(), principal, meta, func(dest []io.Writer) error {
		return copyParts(reader, dest)
	})
}

func attachmentPart(reader *multipart.Reader, name string) (*multipart.Part, error) {
	part, err := reader.NextRawPart()
	if _, large := errors.AsType[*http.MaxBytesError](err); large || errors.Is(err, multipart.ErrMessageTooLarge) {
		return nil, core.ErrAttachmentLimit
	}
	if err != nil {
		return nil, core.ErrAttachmentInvalid
	}
	size := 0
	for key, values := range part.Header {
		for _, v := range values {
			size += len(key) + len(v) + 4
		}
	}
	if size > 8192 {
		return nil, core.ErrAttachmentLimit
	}
	if part.FormName() != name || part.Header.Get("Content-Transfer-Encoding") != "" {
		return nil, core.ErrAttachmentInvalid
	}
	return part, nil
}

func (s *Server) readMetadata(reader *multipart.Reader, principal string) (core.AttachmentUpload, error) {
	var meta core.AttachmentUpload
	part, err := attachmentPart(reader, "metadata")
	if err != nil {
		return meta, err
	}
	input := struct {
		*core.AttachmentUpload
		Files []struct {
			Name string `json:"name"`
			Size *int64 `json:"size"`
		} `json:"files"`
	}{AttachmentUpload: &meta}
	if err = readAttachmentJSON(part, &input); err != nil {
		return meta, err
	}
	for _, file := range input.Files {
		if file.Size == nil {
			return meta, core.ErrAttachmentInvalid
		}
		meta.Files = append(meta.Files, core.AttachmentFile{Name: file.Name, Size: *file.Size})
	}
	if meta.ThreadID == "" || (meta.CWD == "" && !strings.HasPrefix(meta.ThreadID, "agent/")) || meta.InstallationID == "" || meta.PrincipalID == "" {
		return meta, core.ErrAttachmentInvalid
	}
	if meta.PrincipalID != principal {
		return meta, core.ErrAttachmentDenied
	}
	if meta.InstallationID != s.access.InstallationID {
		return meta, core.ErrAttachmentConflict
	}
	return meta, nil
}

func copyParts(reader *multipart.Reader, dest []io.Writer) error {
	for _, w := range dest {
		p, err := attachmentPart(reader, "file")
		if err != nil {
			return err
		}
		if _, err = io.Copy(w, p); err != nil {
			if _, large := errors.AsType[*http.MaxBytesError](err); large {
				return core.ErrAttachmentLimit
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return core.ErrAttachmentInvalid
			}
			return err
		}
	}
	if _, err := reader.NextRawPart(); err != io.EOF {
		return core.ErrAttachmentInvalid
	}
	return nil
}
