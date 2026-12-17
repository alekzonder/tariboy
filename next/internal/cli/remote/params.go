package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func value(kind, raw string) (any, error) {
	switch kind {
	case "string":
		return raw, nil
	case "integer":
		return strconv.ParseInt(raw, 10, 64)
	case "boolean":
		if raw == "true" || raw == "false" {
			return raw == "true", nil
		}
		return nil, errors.New("expected true or false")
	case "array":
		if !strings.HasPrefix(strings.TrimSpace(raw), "[") {
			return []string{raw}, nil
		}
		var v []string
		err := json.Unmarshal([]byte(raw), &v)
		return v, err
	default:
		var v map[string]any
		if err := json.Unmarshal([]byte(raw), &v); err != nil || v == nil {
			return nil, errors.New("expected JSON object")
		}
		return v, nil
	}
}

func (c command) params(args []string) (map[string]any, error) {
	p := map[string]any{}
	pos := 0
	flags := true
	for len(args) > 0 {
		raw := args[0]
		args = args[1:]
		var key string
		if flags && raw == "--" {
			flags = false
			continue
		}
		if flags && strings.HasPrefix(raw, "--") {
			k, v, eq := strings.Cut(raw[2:], "=")
			key = strings.ReplaceAll(k, "-", "_")
			kind, ok := c.Fields[key]
			if !ok {
				return nil, fmt.Errorf("unknown flag --%s", k)
			}
			switch {
			case eq:
				raw = v
			case kind == "boolean" && (len(args) == 0 || args[0] != "false" && args[0] != "true"):
				raw = "true"
			case len(args) == 0 || strings.HasPrefix(args[0], "--"):
				return nil, fmt.Errorf("--%s needs a value", k)
			default:
				raw, args = args[0], args[1:]
			}
		} else {
			if pos >= len(c.Args) {
				return nil, fmt.Errorf("unexpected argument for %s", c.Method)
			}
			key = c.Args[pos]
			pos++
		}
		if _, ok := p[key]; ok {
			return nil, fmt.Errorf("duplicate %s", key)
		}
		v, err := value(c.Fields[key], raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		p[key] = v
	}
	for _, k := range c.Args {
		if k == "stream" {
			continue
		}
		if p[k] == nil || p[k] == "" {
			return nil, fmt.Errorf("missing %s", k)
		}
		if k == "path" || k == "source" {
			abs, err := filepath.Abs(p[k].(string))
			if err != nil {
				return nil, err
			}
			p[k] = abs
		}
	}
	return p, nil
}

func approve(ctx context.Context, c *rpckit.HTTPClient, p map[string]any, in io.Reader, diagnostics io.Writer) error {
	var preview struct {
		Permissions map[string]any `json:"permissions"`
	}
	if err := c.Call(ctx, "core.module.preview", map[string]any{"path": p["path"]}, &preview); err != nil {
		return err
	}
	if preview.Permissions == nil {
		return errors.New("missing module permissions")
	}
	b, err := json.Marshal(preview.Permissions)
	if err != nil {
		return err
	}
	if v, ok := p["approved"]; ok {
		if !reflect.DeepEqual(v, preview.Permissions) {
			return fmt.Errorf("requested permissions differ from --approved: %s", b)
		}
		return nil
	}
	if _, err := fmt.Fprintf(diagnostics, "Install %q with permissions %s? Type yes to approve: ", p["path"], b); err != nil {
		return err
	}
	if in == nil {
		return errors.New("pass --approved with the exact permissions JSON")
	}
	// stdin belongs to the caller. A blocked read ends when the CLI exits or the caller closes it.
	answer := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(in)
		answer <- scanner.Scan() && strings.TrimSpace(scanner.Text()) == "yes"
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case yes := <-answer:
		if !yes {
			return errors.New("installation declined")
		}
	}
	p["approved"] = preview.Permissions
	return nil
}
