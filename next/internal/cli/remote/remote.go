package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (b Binding) Run(ctx context.Context, c config.Config, p map[string]any, machine, follow bool, in io.Reader, out, diagnostics io.Writer) error {
	cl, err := Client(c)
	if err != nil {
		return err
	}
	defer cl.Client.CloseIdleConnections()
	enc := json.NewEncoder(out)
	if !machine {
		enc.SetIndent("", "  ")
	}
	var params any = p
	method := b.Method
	switch b.Definition.Path {
	case "rpc.methods", "rpc.describe":
		return describe(ctx, cl, p, enc)
	case "rpc.call", "rpc.watch":
		method = p["method"].(string)
		follow = follow || b.Definition.Path == "rpc.watch"
		params = p["params"]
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
		if method == "core.module.install" {
			if machine && p["approved"] == nil {
				return errors.New("pass --approved with the exact permissions JSON in --json mode")
			}
			if err := approve(ctx, cl, p, in, diagnostics); err != nil {
				return err
			}
		}
	}
	if b.Raw {
		params = p["params"]
	}
	if follow {
		return watch(ctx, cl, method, params, out)
	}
	var result json.RawMessage
	if err := cl.Call(ctx, method, params, &result); err != nil {
		return err
	}
	if !machine && len(result) > 0 && result[0] == '"' {
		var s string
		if err := json.Unmarshal(result, &s); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, strings.Map(func(r rune) rune {
			if r != '\n' && !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, s))
		return err
	}
	return enc.Encode(result)
}

func describe(ctx context.Context, c *rpckit.HTTPClient, p map[string]any, enc *json.Encoder) error {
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
