package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
)

type Options struct{ Machine, Watch, Detach, Verbose, Debug bool }

func (b Binding) Run(ctx context.Context, c config.Config, p map[string]any, opt Options, in io.Reader, out, diagnostics io.Writer) error {
	cl, err := WorkspaceClient(ctx, c)
	if err != nil {
		return err
	}
	defer cl.Client.CloseIdleConnections()
	enc := output.New(out, opt.Machine, opt.Verbose, b.Definition.Output)
	var params any = p
	method := b.Method
	switch b.Definition.Path {
	case "thread.send":
		result, err := SendThread(ctx, cl, p)
		if err != nil {
			return err
		}
		return enc.Encode(result)
	case "rpc.methods", "rpc.describe":
		var d discovery
		if err := cl.Call(ctx, "daemon.discover", struct{}{}, &d); err != nil {
			return err
		}
		return d.describe(p, enc)
	case "rpc.call", "rpc.watch":
		method = p["method"].(string)
		opt.Watch = opt.Watch || b.Definition.Path == "rpc.watch"
		params = p["params"]
	default:
		if err := b.normalize(p); err != nil {
			return err
		}
	}
	if b.Raw {
		params = p["params"]
	}
	if opt.Watch {
		return watch(ctx, cl, method, params, func(data json.RawMessage) error { return enc.Encode(data) })
	}
	if b.Definition.Model == "operation" || b.Definition.Path == "operation.follow" || b.Definition.Path == "operation.logs" {
		o := observer{Options: opt, client: cl, params: rawParams, out: out, progress: diagnostics, enc: enc}
		return o.run(ctx, b, p, in)
	}
	var result json.RawMessage
	if err := cl.Call(ctx, method, params, &result); err != nil {
		return err
	}
	return enc.Encode(result)
}

func (b Binding) normalize(p map[string]any) error {
	switch b.Definition.Path {
	case "harness.inspect":
		if p["cwd"] == nil {
			p["cwd"] = "."
		}
		fallthrough
	case "thread.create", "thread.list", "thread.update":
		if cwd, ok := p["cwd"].(string); ok && cwd != "" {
			abs, err := filepath.Abs(cwd)
			if err != nil {
				return err
			}
			p["cwd"] = abs
		}
	case "image.build", "module.preview", "module.install":
		key := "path"
		if b.Definition.Path == "image.build" {
			if p["library_ref"] != nil {
				return nil
			}
			key = "source"
		}
		path, ok := p[key].(string)
		if !ok {
			return errors.New("missing command path")
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		p[key] = abs
	}
	return nil
}

func (d discovery) describe(p map[string]any, enc *output.Encoder) error {
	if p["method"] == nil {
		return enc.Encode(d.Methods)
	}
	for _, m := range d.Methods {
		if m.Name == p["method"] {
			return enc.Encode(m)
		}
	}
	return errors.New("unknown method, see tariboy rpc methods")
}

func SendThread(ctx context.Context, c *rpckit.HTTPClient, p any) (json.RawMessage, error) {
	var result json.RawMessage
	err := c.Call(ctx, "core.thread.send", p, &result)
	return result, ThreadSendError(err)
}

func sdkRejected(err error) bool {
	if status, ok := errors.AsType[*sdk.HTTPError](err); ok && (status.Status == 401 || status.Status == 403) {
		return true
	}
	return errors.Is(err, sdk.ErrIncompatible) || errors.Is(err, sdk.ErrCredentials) || errors.Is(err, rpckit.ErrBusy)
}

func ThreadSendError(err error) error {
	if err == nil || sdkRejected(err) {
		return err
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return err
	}
	if errors.Is(err, rpckit.ErrTooLarge) {
		return diagnostickit.New("thread.too_large", "Message exceeds RPC frame limit")
	}
	if _, ok := errors.AsType[*rpckit.Error](err); !ok {
		return diagnostickit.New("thread.uncertain", "Delivery uncertain").WithHint("Check thread get and thread history before resending.")
	}
	return err
}
