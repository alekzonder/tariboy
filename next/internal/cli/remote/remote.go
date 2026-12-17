package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func Run(ctx context.Context, c config.Config, args []string, machine, follow bool, in io.Reader, out, diagnostics io.Writer) error {
	if len(args) < 2 {
		return errors.New("expected command and action")
	}
	cl, err := Client(c)
	if err != nil {
		return err
	}
	defer cl.Client.CloseIdleConnections()
	enc := json.NewEncoder(out)
	if !machine {
		enc.SetIndent("", "  ")
	}
	key := args[0] + " " + args[1]
	cmd, known := builtins[key]
	var params any
	switch {
	case args[0] == "rpc":
		if !known {
			return fmt.Errorf("unknown command %q", key)
		}
		if args[1] == "methods" || args[1] == "describe" {
			err = describe(ctx, cl, args[1:], follow, enc)
			return localHint(err)
		}
		if len(args) < 3 {
			return errors.New("expected RPC method")
		}
		cmd.Method = args[2]
		follow = follow || args[1] == "watch"
		params, err = rawParams(args[3:])
	case known:
		if follow && !cmd.Watch {
			return fmt.Errorf("%s does not support --watch", key)
		}
		var p map[string]any
		p, err = cmd.params(args[2:])
		if err == nil && cmd.Method == "core.module.install" {
			err = approve(ctx, cl, p, in, diagnostics)
		}
		params = p
	default:
		if follow {
			return errors.New("module commands do not support --watch")
		}
		params, err = rawParams(args[2:])
		if err == nil {
			cmd.Method, err = resolve(ctx, cl, args[:2])
		}
	}
	if err != nil {
		return localHint(err)
	}
	if follow {
		return localHint(watch(ctx, cl, cmd.Method, params, out))
	}
	var result json.RawMessage
	if err := cl.Call(ctx, cmd.Method, params, &result); err != nil {
		return localHint(err)
	}
	if !machine && len(result) > 0 && result[0] == '"' {
		var s string
		if err := json.Unmarshal(result, &s); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, s)
		return err
	}
	return enc.Encode(result)
}

func localHint(err error) error {
	var e *net.OpError
	if errors.As(err, &e) && e.Op == "dial" && e.Net == "unix" {
		return fmt.Errorf("%w (start the daemon with tariboy daemon start)", err)
	}
	return err
}

func rawParams(args []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(args) != 1 || !json.Valid([]byte(args[0])) {
		return nil, errors.New("expected one JSON argument")
	}
	return json.RawMessage(args[0]), nil
}

type discovery struct {
	Commands []struct {
		Path   []string
		Method string
	}
	Methods []rpckit.Method
}

func describe(ctx context.Context, c *rpckit.HTTPClient, args []string, follow bool, enc *json.Encoder) error {
	if follow || args[0] == "methods" && len(args) != 1 || args[0] == "describe" && len(args) != 2 {
		return errors.New("expected rpc methods or rpc describe METHOD")
	}
	var d discovery
	if err := c.Call(ctx, "daemon.discover", struct{}{}, &d); err != nil {
		return err
	}
	if args[0] == "methods" {
		return enc.Encode(d.Methods)
	}
	for _, m := range d.Methods {
		if m.Name == args[1] {
			return enc.Encode(m)
		}
	}
	return fmt.Errorf("unknown method %q", args[1])
}

func resolve(ctx context.Context, c *rpckit.HTTPClient, path []string) (string, error) {
	switch path[0] {
	case "core", "daemon", "config", "paths", "help", "version", "completion", "doctor", "rpc":
		return "", fmt.Errorf("reserved command group %q", path[0])
	}
	for _, key := range Paths() {
		if strings.HasPrefix(key, path[0]+" ") {
			return "", fmt.Errorf("unknown command %q", strings.Join(path, " "))
		}
	}
	var d discovery
	if err := c.Call(ctx, "daemon.discover", struct{}{}, &d); err != nil {
		return "", err
	}
	var method string
	for _, cmd := range d.Commands {
		if !slices.Equal(cmd.Path, path) {
			continue
		}
		if method != "" || !strings.HasPrefix(cmd.Method, path[0]+".") || strings.Count(cmd.Method, ".") != 2 {
			return "", errors.New("invalid or conflicting module binding")
		}
		method = cmd.Method
	}
	for _, m := range d.Methods {
		if m.Name == method && method != "" {
			return method, nil
		}
	}
	return "", fmt.Errorf("unknown command %q", strings.Join(path, " "))
}
