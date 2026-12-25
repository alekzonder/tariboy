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

	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

func (o *observer) approve(ctx context.Context, p map[string]any, in io.Reader, diagnostics io.Writer) (string, error) {
	var preview struct {
		Programs    json.RawMessage `json:"programs"`
		Digest      string
		Permissions map[string]any `json:"permissions"`
	}
	if o.conn != nil {
		var install core.CoreModuleInstallParams
		if err := decodeParams(p, &install); err != nil {
			return "", err
		}
		result, err := core.NewClient(o.conn).Daemon.Operation.Preview(ctx, core.DaemonOperationPreviewParams{Path: install.Path})
		if err != nil {
			return "", err
		}
		if err := convert(result, &preview); err != nil {
			return "", err
		}
	} else if err := o.client.Call(ctx, "daemon.operation.preview", map[string]any{"path": p["path"]}, &preview); err != nil {
		return "", err
	}
	if preview.Digest == "" || preview.Permissions == nil {
		return "", errors.New("missing module permissions")
	}
	b, err := json.Marshal(preview.Permissions)
	if err != nil {
		return "", err
	}
	if v, ok := p["approved"]; ok {
		approved, err := json.Marshal(v)
		var supplied map[string]any
		if err != nil || json.Unmarshal(approved, &supplied) != nil {
			return "", errors.New("invalid approval")
		}
		if !reflect.DeepEqual(supplied, preview.Permissions) {
			return "", fmt.Errorf("requested permissions differ from --approved: %s", b)
		}
		return preview.Digest, nil
	}
	if len(preview.Programs) != 0 {
		if _, err := fmt.Fprintf(diagnostics, "Module programs %s\n", preview.Programs); err != nil {
			return "", err
		}
	}
	if _, err := fmt.Fprintf(diagnostics, "Install module with permissions %s? Type yes to approve: ", b); err != nil {
		return "", err
	}
	if in == nil {
		return "", errors.New("pass --approved with the exact permissions JSON")
	}
	// stdin belongs to the caller. A blocked read ends when the CLI exits or the caller closes it.
	answer := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(in)
		answer <- scanner.Scan() && strings.TrimSpace(scanner.Text()) == "yes"
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case yes := <-answer:
		if !yes {
			return "", errors.New("installation declined")
		}
	}
	p["approved"] = preview.Permissions
	return preview.Digest, nil
}
