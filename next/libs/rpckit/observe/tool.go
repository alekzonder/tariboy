package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// ToolClient uses one iteration's private socket and bearer for both RPC and telemetry.
type ToolClient struct{ rpc rpckit.HTTPClient }

func NewToolClient(socket, token string) *ToolClient {
	return &ToolClient{rpc: rpckit.HTTPClient{URL: "http://local/rpc", Client: rpckit.UnixClient(socket), Header: http.Header{"Authorization": {"Bearer " + token}}}}
}

func (c *ToolClient) Close() { c.rpc.Client.CloseIdleConnections() }

var toolName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}\.[a-z][a-z0-9_-]{0,62}$`)

func toolAction(method string, params any) (string, string) {
	switch {
	case strings.HasPrefix(method, "core.mail."):
		return "mail", "tool.rpc.mail"
	case method == "core.tool.list":
		return "core.tool.list", "tool.rpc.call"
	case method == "core.tool.call":
		fields, _ := params.(map[string]any)
		name, _ := fields["name"].(string)
		if toolName.MatchString(name) {
			return name, "tool.rpc.invoke"
		}
	}
	return "", ""
}

// Call checks the current grant for each operation. Only the RPC determines its result.
func (c *ToolClient) Call(ctx context.Context, method string, params, result any) error {
	grant, action := toolAction(method, params)
	var policy Policy
	deadline, limited := ctx.Deadline()
	if grant != "" && (!limited || time.Until(deadline) > 200*time.Millisecond) {
		policy = c.telemetry(ctx, grant, nil)
	}
	b := New("tool", policy)
	ctx, end := b.Begin(ctx, action)
	parent := ""
	if policy.Tracing {
		parent = Parent(ctx)
	}
	err := c.rpc.Call(rpckit.WithTraceparent(ctx, parent), method, params, result)
	end(err)
	if data := b.Drain(); len(data) > 0 {
		c.telemetry(ctx, grant, data)
	}
	return err
}

func (c *ToolClient) telemetry(ctx context.Context, grant string, data []byte) Policy {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	method := http.MethodGet
	if data != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://local/telemetry", bytes.NewReader(data))
	if err != nil {
		return Policy{}
	}
	req.Header = c.rpc.Header.Clone()
	req.Header.Set("X-Tariboy-Grant", grant)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.rpc.Client.Do(req)
	if err != nil {
		return Policy{}
	}
	defer res.Body.Close()
	if data != nil || res.StatusCode != http.StatusOK {
		return Policy{}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1025))
	var policy Policy
	if err != nil || len(raw) > 1024 || json.Unmarshal(raw, &policy) != nil {
		return Policy{}
	}
	return policy
}

// BindTool accepts only the granted action and adds the iteration from
// the authenticated socket. The host still validates the full batch.
func BindTool(data []byte, action, id string) []byte {
	var rows []struct {
		record
		IterationID string `json:"iteration_id"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&rows) != nil || len(rows) == 0 || len(rows) > 64 || len(bytes.TrimSpace(data[d.InputOffset():])) != 0 {
		return nil
	}
	for i, r := range rows {
		if r.IterationID != "" || !(r.Name == action && r.Message == "" || r.Name == "" && r.Message == action) {
			return nil
		}
		rows[i].IterationID = id
	}
	out, err := json.Marshal(rows)
	if err != nil || len(out) > 64<<10 {
		return nil
	}
	return out
}
