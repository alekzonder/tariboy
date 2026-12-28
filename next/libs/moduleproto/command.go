package moduleproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// OperationSchema limits the data a provider can publish in durable history.
type OperationSchema struct {
	Stages map[string]string `json:"stages"`
	Result map[string]string `json:"result"`
}

var sha256Hex = regexp.MustCompile(`^[a-f0-9]{64}$`)
var privateKey = regexp.MustCompile(`(?i)secret|token|key|password|credential|authorization|sk-[a-z0-9_-]{10,}`)

func (b Binding) validateCommand(owner string, tool bool) error {
	c := b.Command
	if c == nil && b.Operation == nil {
		return nil
	}
	if tool || c == nil || c.Path != owner+"."+b.Name || c.Watchable || c.Validate() != nil {
		return errors.New("invalid module command")
	}
	if c.Model == "request" && b.Operation == nil {
		return nil
	}
	o := b.Operation
	if c.Model != "operation" || o == nil || len(o.Stages) == 0 || len(o.Stages) > 32 || o.Result == nil || len(o.Result) > 32 {
		return errors.New("invalid operation description")
	}
	return o.validate()
}
func (o *OperationSchema) validate() error {
	for name, label := range o.Stages {
		if !identifier.MatchString(name) || strings.TrimSpace(label) == "" || len(label) > 128 || strings.IndexFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return errors.New("invalid operation stage")
		}
	}
	for name, kind := range o.Result {
		if !identifier.MatchString(name) || privateKey.MatchString(name) || kind != "integer" && kind != "boolean" && kind != "sha256" {
			return errors.New("invalid operation result field")
		}
	}
	return nil
}

// PublicResult re-encodes only the exact declared set of bounded scalar fields.
func (o OperationSchema) PublicResult(raw json.RawMessage) (json.RawMessage, error) {
	invalid := errors.New("invalid module operation result")
	if len(raw) > 4096 || !json.Valid(raw) || checkKeys(json.NewDecoder(bytes.NewReader(raw))) != nil {
		return nil, invalid
	}
	var values map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&values) != nil || values == nil || len(values) != len(o.Result) {
		return nil, invalid
	}
	for name, kind := range o.Result {
		switch v := values[name].(type) {
		case string:
			if kind != "sha256" || !sha256Hex.MatchString(v) {
				return nil, invalid
			}
		case bool:
			if kind != "boolean" {
				return nil, invalid
			}
		case json.Number:
			if _, err := v.Int64(); err != nil || kind != "integer" {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
	}
	return json.Marshal(values)
}

const (
	OperationMethod = "operation"
	ProgressMethod  = "progress"
)

type OperationCall struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type Progress struct {
	ID      int64  `json:"id"`
	Stage   string `json:"stage"`
	Current int64  `json:"current"`
	Total   int64  `json:"total"`
}

type operationKey struct{}

func OperationID(ctx context.Context) int64 {
	id, _ := ctx.Value(operationKey{}).(int64)
	return id
}

// RegisterOperations lets a provider reuse its existing synchronous handlers.
func RegisterOperations(r *rpckit.Registry) error {
	return rpckit.Register(r, OperationMethod, func(ctx context.Context, p OperationCall) (json.RawMessage, error) {
		var out json.RawMessage
		service, method, ok := strings.Cut(p.Method, ".")
		if !ok || !identifier.MatchString(service) || !identifier.MatchString(method) || p.ID <= 0 {
			return nil, errors.New("invalid operation invocation")
		}
		err := r.Call(rpckit.WithLongCall(context.WithValue(ctx, operationKey{}, p.ID), p.Method), p.Method, p.Params, &out)
		return out, err
	})
}

// Report is a no-op on a direct synchronous invocation.
func Report(ctx context.Context, stage string, current, total int64) error {
	id := OperationID(ctx)
	if id == 0 {
		return nil
	}
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil {
		return errors.New("missing module connection")
	}
	return peer.Call(ctx, ProgressMethod, Progress{ID: id, Stage: stage, Current: current, Total: total}, nil)
}
