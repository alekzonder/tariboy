package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

type sdkBinding struct {
	request   func(context.Context, map[string]any, bool, *output.Encoder) error
	operation func(map[string]any) (json.RawMessage, error)
}

// RunSDK executes a parsed workspace command against the selected operator.
func (b Binding) RunSDK(ctx context.Context, c config.Config, p map[string]any, opt Options, in io.Reader, out, diagnostics io.Writer) error {
	path := b.Definition.Path
	if path == "rpc.call" || path == "rpc.watch" {
		return b.Run(ctx, c, p, opt, in, out, diagnostics)
	}
	if b.dynamic {
		if strings.HasPrefix(b.Method, "core.") || strings.HasPrefix(b.Method, "daemon.") {
			return errors.New("invalid module method")
		}
		if b.Definition.Model == "request" {
			return b.Run(ctx, c, p, opt, in, out, diagnostics)
		}
	}
	if err := b.normalize(p); err != nil {
		return err
	}
	conn, err := Connection(ctx, c)
	if err != nil {
		return err
	}
	client := core.NewClient(conn)
	enc := output.New(out, opt.Machine, opt.Verbose, b.Definition.Output)
	if path == "rpc.methods" || path == "rpc.describe" {
		d, err := discoverSDK(ctx, client)
		if err != nil {
			return err
		}
		return d.describe(p, enc)
	}
	binding := sdkBindings(client)[b.Method]
	if b.dynamic {
		binding.operation = rawParams
	}
	if path == "operation.follow" || path == "operation.logs" || binding.operation != nil && b.Definition.Model == "operation" {
		o := observer{Options: opt, conn: conn, config: c, params: binding.operation, out: out, progress: diagnostics, enc: enc}
		return o.run(ctx, b, p, in)
	}
	if b.Definition.Model != "request" || binding.request == nil {
		return errors.New("missing SDK command binding")
	}
	return binding.request(ctx, p, opt.Watch, enc)
}

func convert(value, dst any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

// The SDK must preserve every supplied value and omission, including explicit clears.
func decodeParams(p map[string]any, params any) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(params); err != nil {
		return err
	}
	wire, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if bytes.Equal(data, wire) {
		return nil
	}
	var original, encoded any
	for _, item := range []struct {
		raw []byte
		dst *any
	}{{data, &original}, {wire, &encoded}} {
		d := json.NewDecoder(bytes.NewReader(item.raw))
		d.UseNumber()
		if err := d.Decode(item.dst); err != nil {
			return err
		}
	}
	if !reflect.DeepEqual(original, encoded) {
		return errors.New("SDK parameters differ from command arguments")
	}
	return nil
}

func rawParams(p map[string]any) (json.RawMessage, error) { return json.Marshal(p) }

func operationParams[P any](p map[string]any) (json.RawMessage, error) {
	var params P
	if err := decodeParams(p, &params); err != nil {
		return nil, err
	}
	return json.Marshal(params)
}

type subscribe[P, R any] func(context.Context, P, func(R), func(error)) (func() error, error)

func request[P, R any](call func(context.Context, P) (R, error), watch subscribe[P, R]) sdkBinding {
	return sdkBinding{request: func(ctx context.Context, p map[string]any, follow bool, enc *output.Encoder) error {
		var params P
		if err := decodeParams(p, &params); err != nil {
			return err
		}
		if follow {
			if watch == nil {
				return errors.New("command does not support --watch")
			}
			return watchSDK(ctx, watch, params, func(result R) error { return enc.Encode(result) })
		}
		result, err := call(ctx, params)
		if err != nil {
			if _, ok := any(params).(core.CoreThreadSendParams); ok {
				return ThreadSendError(err)
			}
			return err
		}
		return enc.Encode(result)
	}}
}

// Drain snapshots outside SDK callbacks. Rendering and fetching logs can block.
func watchSDK[P, R any](ctx context.Context, watch subscribe[P, R], params P, receive func(R) error) error {
	latest := make(chan R, 1)
	failed := make(chan error, 1)
	stop, err := watch(ctx, params, func(result R) {
		select {
		case <-latest:
		default:
		}
		latest <- result
	}, func(err error) {
		select {
		case failed <- err:
		default:
		}
	})
	if err != nil {
		return err
	}
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case result := <-latest:
			if err := receive(result); err != nil {
				return err
			}
		}
	}
}
