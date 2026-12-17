package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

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
		approved, err := json.Marshal(v)
		var supplied map[string]any
		if err != nil || json.Unmarshal(approved, &supplied) != nil {
			return errors.New("invalid approval")
		}
		if !reflect.DeepEqual(supplied, preview.Permissions) {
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
