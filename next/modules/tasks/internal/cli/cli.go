package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

var markers = []string{"TARIBOY_AGENT", "TARIBOY_ITERATION", "TARIBOY_SKILLS_DIR", "TARIBOY_TOOLS_SOCKET", "TARIBOY_TOOLS_TOKEN"}

func operator(ctx context.Context, args []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "tariboy", append([]string{"tasks"}, args...)...)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	return cmd.Run()
}

func tool(ctx context.Context, client *rpckit.HTTPClient, name string, params map[string]any, result any) error {
	return client.Call(ctx, "core.tool.call", map[string]any{"name": "tasks." + name, "params": params}, result)
}

func version(ctx context.Context, client *rpckit.HTTPClient, key string) (int64, error) {
	var item struct {
		Version int64 `json:"version"`
	}
	if client == nil {
		var buf strings.Builder
		if err := operator(ctx, []string{"show", key, "--json"}, &buf); err != nil {
			return 0, err
		}
		if err := json.Unmarshal([]byte(buf.String()), &item); err != nil {
			return 0, err
		}
	} else if err := tool(ctx, client, "show", map[string]any{"key": key}, &item); err != nil {
		return 0, err
	}
	if item.Version < 1 {
		return 0, errors.New("missing task version")
	}
	return item.Version, nil
}

func Run(ctx context.Context, args []string, out io.Writer) error {
	var client *rpckit.HTTPClient
	if slices.ContainsFunc(markers, func(k string) bool { _, set := os.LookupEnv(k); return set }) {
		socket, token := os.Getenv("TARIBOY_TOOLS_SOCKET"), os.Getenv("TARIBOY_TOOLS_TOKEN")
		if !filepath.IsAbs(socket) || token == "" {
			return errors.New("incomplete iteration environment")
		}
		client = &rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(socket), Header: http.Header{"Authorization": {"Bearer " + token}}}
		defer client.Client.CloseIdleConnections()
	}
	var positional []string
	var help, compact bool
	for i, a := range args {
		switch a {
		case "--":
			positional = append(positional, args[i:]...)
		case "-h", "--help":
			help = true
		case "--json":
			compact = true
		default:
			positional = append(positional, a)
		}
		if a == "--" {
			break
		}
	}
	m := Manifest()
	if len(positional) == 0 {
		fmt.Fprintln(out, "Usage: ttasks COMMAND [arguments] [--json]")
		for _, b := range m.Commands {
			fmt.Fprintf(out, "  %-15s %s\n", b.Name, b.Command.Summary)
		}
		return nil
	}
	name := positional[0]
	for _, b := range m.Commands {
		if b.Name != name {
			continue
		}
		if help {
			fmt.Fprint(out, strings.ReplaceAll(b.Command.HelpFor("ttasks"), "ttasks tasks ", "ttasks "))
			return nil
		}
		params, err := b.Command.Parse(positional[1:])
		if err != nil {
			return err
		}
		if slices.Contains([]string{"update", "assign", "move", "done"}, name) && params["version"] == nil {
			v, err := version(ctx, client, params["key"].(string))
			if err != nil {
				return err
			}
			params["version"] = v
			flag := "--" + expectedVersionFlag + "=" + strconv.FormatInt(v, 10)
			if i := slices.Index(args, "--"); i >= 0 {
				args = slices.Insert(args, i, flag)
			} else {
				args = append(args, flag)
			}
		}
		if client == nil {
			return operator(ctx, args, out)
		}
		var result json.RawMessage
		if err := tool(ctx, client, name, params, &result); err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		if !compact {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(result)
	}
	return errors.New("unknown command, see ttasks --help")
}
