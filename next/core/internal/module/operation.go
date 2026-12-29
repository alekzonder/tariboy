package module

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (h *Host) progressHandler(s *Session) func(context.Context, moduleproto.Progress) (struct{}, error) {
	return func(_ context.Context, p moduleproto.Progress) (struct{}, error) {
		s.progressMu.Lock()
		defer s.progressMu.Unlock()
		report := s.progress[p.ID]
		if report == nil || h.Ready(s.Manifest.Name) != s {
			return struct{}{}, service.Denied()
		}
		return struct{}{}, report(p)
	}
}

func (h *Host) PrepareOperation(ctx context.Context, method string, params json.RawMessage) (moduleproto.Binding, func(context.Context, int64, func(moduleproto.Progress)) (json.RawMessage, error), error) {
	var zero moduleproto.Binding
	if err := ctx.Err(); err != nil {
		return zero, nil, err
	}
	owner, local, _ := strings.Cut(method, ".")
	s := h.Ready(owner)
	if s == nil {
		return zero, nil, service.Denied()
	}
	for _, b := range s.Manifest.Commands {
		if b.Method != local || b.Operation == nil {
			continue
		}
		values, err := b.Command.ValidateParams(params)
		if err != nil {
			return zero, nil, &rpckit.Error{Code: -32602, Message: "invalid module operation parameters"}
		}
		raw, err := json.Marshal(values)
		if err == nil && s.Manifest.CallerContext {
			raw, err = json.Marshal(moduleproto.Invocation{
				Caller: moduleproto.Caller{Kind: "operator", Name: "local"},
				Params: raw,
			})
		}
		if err != nil {
			return zero, nil, err
		}
		return b, func(ctx context.Context, id int64, report func(moduleproto.Progress)) (json.RawMessage, error) {
			return h.executeOperation(ctx, s, moduleproto.OperationCall{ID: id, Method: local, Params: raw}, b.Operation, report)
		}, nil
	}
	return zero, nil, service.Denied()
}

func (h *Host) executeOperation(ctx context.Context, s *Session, call moduleproto.OperationCall, schema *moduleproto.OperationSchema, report func(moduleproto.Progress)) (_ json.RawMessage, err error) {
	ctx, end := h.hooks.begin(ctx, "core.module.operation")
	defer func() { end(err) }()
	if call.ID <= 0 || h.Ready(s.Manifest.Name) != s {
		return nil, service.Denied()
	}
	s.progressMu.Lock()
	if s.progress == nil {
		s.progress = make(map[int64]func(moduleproto.Progress) error)
	}
	if s.progress[call.ID] != nil {
		s.progressMu.Unlock()
		return nil, errors.New("duplicate operation ID")
	}
	s.progress[call.ID] = func(p moduleproto.Progress) error {
		if ctx.Err() != nil || schema.Stages[p.Stage] == "" || p.Current < 0 || p.Current > p.Total {
			return errors.New("invalid progress")
		}
		if report != nil {
			report(p)
		}
		return nil
	}
	s.progressMu.Unlock()
	defer func() { s.progressMu.Lock(); delete(s.progress, call.ID); s.progressMu.Unlock() }()
	var out json.RawMessage
	// Operator API versions do not apply to module RPCs or their callbacks.
	ctx = rpckit.WithAPIVersion(ctx, "")
	err = s.Peer.Call(rpckit.WithLongCall(h.hooks.outgoing(ctx), moduleproto.OperationMethod), moduleproto.OperationMethod, call, &out)
	if err != nil || h.Ready(s.Manifest.Name) != s {
		if ctx.Err() != nil {
			rpcErr, ok := errors.AsType[*rpckit.Error](err)
			if errors.Is(err, context.Canceled) || ok && rpcErr.Code == rpckit.Canceled {
				return nil, ctx.Err()
			}
		}
		return nil, diagnostickit.New("module.unconfirmed", "Module operation outcome is unconfirmed").WithHint("The module may have made changes. Inspect its state before retrying.")
	}
	result, err := schema.PublicResult(out)
	if err != nil {
		return nil, diagnostickit.New("module.invalid_result", "Module returned an invalid operation result").WithHint("The module may have made changes. Inspect its state before retrying.")
	}
	return result, nil
}
