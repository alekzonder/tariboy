package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
)

var markers = []string{"TARIBOY_AGENT", "TARIBOY_ITERATION", "TARIBOY_SKILLS_DIR", "TARIBOY_TOOLS_SOCKET", "TARIBOY_TOOLS_TOKEN"}

func operator(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "tariboy", append([]string{"tasks"}, args...)...)
}

func tool(ctx context.Context, client *observe.ToolClient, name string, params map[string]any, result any) error {
	err := client.Call(ctx, "core.tool.call", map[string]any{"name": "tasks." + name, "params": params}, result)
	if e, ok := errors.AsType[*rpckit.Error](err); ok {
		if d := taskerr.Decode(e.Data); d != nil {
			return d
		}
	}
	return err
}

func version(ctx context.Context, client *observe.ToolClient, key string) (int64, error) {
	var item struct {
		Version int64 `json:"version"`
	}
	if client == nil {
		buf, err := operator(ctx, "show", key, "--json").Output()
		if err != nil {
			return 0, err
		}
		if err := json.Unmarshal(buf, &item); err != nil {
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

func synopsis(name string, fields []commandkit.Field) string {
	for _, field := range fields {
		if !field.Positional {
			continue
		}
		arg := "<" + field.Name + ">"
		if !field.Required {
			arg = "[" + arg + "]"
		}
		name += " " + arg
	}
	return name
}

func Run(ctx context.Context, args []string, out io.Writer) error {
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
	if len(positional) > 0 && positional[0] == "help" {
		positional, help = positional[1:], true
	}
	m := Manifest()
	if len(positional) == 0 {
		fmt.Fprintln(out, "Usage: ttasks COMMAND [arguments] [--json]")
		for _, b := range m.Commands {
			fmt.Fprintf(out, "  %-36s %s\n", synopsis(b.Name, b.Command.Fields), b.Command.Summary)
		}
		fmt.Fprintln(out, "\nUse ttasks help COMMAND for arguments and examples.")
		fmt.Fprintln(out, "Example: ttasks create DEV 'Check timeouts' --assignee alice")
		return nil
	}
	name := positional[0]
	suggestion := ""
	for _, b := range m.Commands {
		if b.Name != name {
			if commandkit.CloseName(name, b.Name) {
				suggestion = " Did you mean ttasks " + b.Name + "?"
			}
			continue
		}
		// ttasks can supply the version required by the provider.
		versioned := false
		for i, f := range b.Command.Fields {
			if f.Key == "version" {
				versioned = true
				b.Command.Fields[i].Required = false
			}
		}
		if help {
			text := strings.ReplaceAll(b.Command.HelpFor("tariboy"), "tariboy tasks ", "ttasks ")
			for line := range strings.SplitAfterSeq(text, "\n") {
				// commandkit includes operator-only flags that ttasks does not parse.
				if !strings.Contains(line, "--verbose") && !strings.Contains(line, "--debug") {
					fmt.Fprint(out, line)
				}
			}
			return nil
		}
		params, err := b.Command.Parse(positional[1:])
		if err != nil {
			return taskerr.Invalid(err.Error(), "Run ttasks "+name+" --help for usage.")
		}
		queue, _ := params["queue"].(string)
		if err := taskerr.CheckQueue(name, queue); err != nil {
			return err
		}
		return execute(ctx, args, out, name, params, compact, versioned)
	}
	return taskerr.Invalid("Unknown command."+suggestion, "Run ttasks --help to list commands.")
}

func execute(ctx context.Context, args []string, out io.Writer, name string, params map[string]any, compact, versioned bool) error {
	var client *observe.ToolClient
	if slices.ContainsFunc(markers, func(k string) bool { _, set := os.LookupEnv(k); return set }) {
		socket, token := os.Getenv("TARIBOY_TOOLS_SOCKET"), os.Getenv("TARIBOY_TOOLS_TOKEN")
		if !filepath.IsAbs(socket) || token == "" {
			return errors.New("incomplete iteration environment")
		}
		client = observe.NewToolClient(socket, token)
		defer client.Close()
	}
	if versioned && params["version"] == nil {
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
		cmd := operator(ctx, args...)
		cmd.Stdout, cmd.Stderr = out, os.Stderr
		return cmd.Run()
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
