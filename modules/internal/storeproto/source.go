package storeproto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/imagecontract"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	OpenPath          = "/sources/open"
	ConfirmPath       = "/sources/confirm"
	CheckPath         = "/sources/check"
	StreamContentType = "application/x-ndjson"

	MaxLineBytes = 128 << 10 // includes the terminating newline
	MaxLogBytes  = 32 << 10  // before base64 encoding

	KindImage    = "image"
	KindAuto     = "auto"
	KindWorkflow = "workflow"

	EventPreflight = "preflight"
	EventLog       = "log"
	EventReady     = "ready"
	EventError     = "error"
)

var (
	sourceIDPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`) // crypto/rand.Text
	commitPattern   = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	lockPattern     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

type OpenRequest struct {
	Kind     string `json:"kind"`
	Selector string `json:"selector"`
}

// DecodeOpenRequest leaves selector validation and diagnostics to the catalog.
func DecodeOpenRequest(raw []byte) (OpenRequest, error) {
	var r OpenRequest
	if len(raw) > modproto.MaxServiceRequestBody || !modproto.ValidUnicodeJSON(raw) ||
		len(modproto.ExactJSONFields(raw, "kind", "selector")) != 2 || json.Unmarshal(raw, &r) != nil ||
		(r.Kind != KindImage && r.Kind != KindAuto && r.Kind != KindWorkflow) {
		return OpenRequest{}, errors.New("invalid store source request")
	}
	return r, nil
}

// SourceID is both the control request and the result of a successful control.
type SourceID struct {
	ID string `json:"id"`
}

func (id *SourceID) UnmarshalJSON(raw []byte) error {
	type wire SourceID
	var v wire
	if len(raw) > modproto.MaxServiceRequestBody || !modproto.ValidUnicodeJSON(raw) ||
		len(modproto.ExactJSONFields(raw, "id")) != 1 || json.Unmarshal(raw, &v) != nil || !sourceIDPattern.MatchString(v.ID) {
		return errors.New("invalid store source ID")
	}
	*id = SourceID(v)
	return nil
}

// SourceEvent describes one message on the held stream. Use EncodeEvent and
// DecodeEvent to enforce the shape for the requested kind.
type SourceEvent struct {
	Event      string `json:"event"`
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Path       string `json:"path,omitempty"`
	SourcePath string `json:"source_path,omitempty"`
	Commit     string `json:"commit,omitempty"`
	LockDigest string `json:"lock_digest,omitempty"`
	Data       []byte `json:"data,omitempty"`
	Status     int    `json:"status,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
}

var eventFields = map[string][]string{
	EventPreflight: {"event", "id", "name", "path", "source_path", "commit", "lock_digest"},
	EventLog:       {"event", "id", "data"},
	EventReady:     {"event", "id", "path"},
	EventError:     {"event", "id", "status", "code", "message"},
}

// EncodeEvent returns one complete NDJSON line, including its delimiter.
func EncodeEvent(kind string, e SourceEvent) ([]byte, error) {
	if !e.valid(kind) {
		return nil, errors.New("invalid store source event")
	}
	var wire any = e
	if e.Event == EventPreflight {
		// Manual preflight must carry both fields even when empty.
		wire = struct {
			SourceEvent
			Commit     string `json:"commit"`
			LockDigest string `json:"lock_digest"`
		}{e, e.Commit, e.LockDigest}
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}
	if len(raw)+1 > e.lineLimit() {
		return nil, errors.New("store source event exceeds size limit")
	}
	return append(raw, '\n'), nil
}

// DecodeEvent requires a single terminated line. The caller checks the
// sequence of events and that the ID stays the same throughout the stream.
func DecodeEvent(kind string, line []byte) (SourceEvent, error) {
	var e SourceEvent
	if len(line) > MaxLineBytes || len(line) == 0 || bytes.IndexByte(line, '\n') != len(line)-1 ||
		!modproto.ValidUnicodeJSON(line) || json.Unmarshal(line, &e) != nil || len(line) > e.lineLimit() || !e.valid(kind) {
		return SourceEvent{}, errors.New("invalid store source event")
	}
	keys := eventFields[e.Event]
	fields := modproto.ExactJSONFields(line, keys...)
	if len(fields) != len(keys) {
		return SourceEvent{}, errors.New("invalid store source event fields")
	}
	// encoding/json also accepts integer arrays for []byte.
	if e.Event == EventLog && string(fields["data"]) != `"`+base64.StdEncoding.EncodeToString(e.Data)+`"` {
		return SourceEvent{}, errors.New("invalid store source log encoding")
	}
	return e, nil
}

func (e SourceEvent) lineLimit() int {
	if e.Event == EventError {
		return modproto.MaxServiceErrorBody
	}
	return MaxLineBytes
}

func (e SourceEvent) valid(kind string) bool {
	image := kind == KindImage || kind == KindAuto
	if !sourceIDPattern.MatchString(e.ID) || (!image && (kind != KindWorkflow || e.Event != EventReady)) {
		return false
	}
	if e.Event != EventPreflight && (e.Name != "" || e.SourcePath != "" || e.Commit != "" || e.LockDigest != "") {
		return false
	}
	if e.Event != EventError && (e.Status != 0 || e.Code != "" || e.Message != "") {
		return false
	}
	if e.Event != EventLog && e.Data != nil {
		return false
	}
	switch e.Event {
	case EventPreflight:
		return e.validPreflight(kind)
	case EventReady:
		return validPath(e.Path)
	case EventLog:
		return e.Path == "" && len(e.Data) > 0 && len(e.Data) <= MaxLogBytes
	case EventError:
		return e.Path == "" && e.validError()
	}
	return false
}

func validPath(path string) bool {
	return filepath.IsAbs(path) && !strings.ContainsRune(path, 0) && utf8.ValidString(path)
}

func (e SourceEvent) validPreflight(kind string) bool {
	if !imagecontract.ValidName(e.Name) || !validPath(e.Path) || !validPath(e.SourcePath) {
		return false
	}
	if kind == KindAuto {
		return commitPattern.MatchString(e.Commit) && lockPattern.MatchString(e.LockDigest)
	}
	return e.Commit == "" && e.LockDigest == ""
}

func (e SourceEvent) validError() bool {
	return e.Status >= 400 && e.Status < 600 && strings.TrimSpace(e.Code) != "" && strings.TrimSpace(e.Message) != "" &&
		utf8.ValidString(e.Code) && utf8.ValidString(e.Message)
}
