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
)

type Options struct{ Machine, Watch, Detach, Verbose, Debug bool }

func (b Binding) Run(ctx context.Context, c config.Config, p map[string]any, opt Options, in io.Reader, out, diagnostics io.Writer) error {
	cl, err := Client(c)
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
		return describe(ctx, cl, p, enc)
	case "rpc.call", "rpc.watch":
		method = p["method"].(string)
		opt.Watch = opt.Watch || b.Definition.Path == "rpc.watch"
		params = p["params"]
	case "harness.inspect":
		if p["cwd"] == nil {
			p["cwd"] = "."
		}
		fallthrough
	case "thread.create", "thread.list", "thread.update":
		if cwd, ok := p["cwd"].(string); ok && cwd != "" {
			p["cwd"], err = filepath.Abs(cwd)
			if err != nil {
				return err
			}
		}
	case "image.build", "module.preview", "module.install":
		key := "path"
		if b.Definition.Path == "image.build" {
			key = "source"
		}
		abs, err := filepath.Abs(p[key].(string))
		if err != nil {
			return err
		}
		p[key] = abs
	}
	if b.Raw {
		params = p["params"]
	}
	if opt.Watch {
		return watch(ctx, cl, method, params, func(data json.RawMessage) error { return enc.Encode(data) })
	}
	if b.Definition.Model == "operation" || b.Definition.Path == "operation.follow" || b.Definition.Path == "operation.logs" {
		o := observer{Options: opt, client: cl, out: out, progress: diagnostics, enc: enc}
		return o.run(ctx, b, p, in)
	}
	var result json.RawMessage
	if err := cl.Call(ctx, method, params, &result); err != nil {
		return err
	}
	return enc.Encode(result)
}

func describe(ctx context.Context, c *rpckit.HTTPClient, p map[string]any, enc *output.Encoder) error {
	var d discovery
	if err := c.Call(ctx, "daemon.discover", struct{}{}, &d); err != nil {
		return err
	}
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
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return nil, err
	}
	if errors.Is(err, rpckit.ErrTooLarge) {
		return nil, diagnostickit.New("thread.too_large", "Message exceeds RPC frame limit")
	}
	if _, ok := errors.AsType[*rpckit.Error](err); !ok && err != nil {
		return nil, diagnostickit.New("thread.uncertain", "Delivery uncertain").WithHint("Check thread get and thread history before resending.")
	}
	return result, err
}
