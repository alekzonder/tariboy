package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var errAuditRedelivery = errors.New("redelivery audit not acknowledged")

// AuditRedelivery reports one committed delivery. Never retry a lost reply:
// the core may already have written the event. Only return local diagnostics.
func (c *Client) AuditRedelivery(ctx context.Context, agent string, req modproto.RedeliveryAuditRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	resp, err := c.postNoRedirect(ctx, "agents/"+url.PathEscape(agent)+"/audit/redelivery", req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && redeliveryAcknowledged(resp.Body) {
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errAuditRedelivery
}

func redeliveryAcknowledged(body io.Reader) bool {
	const limit = 4096
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || len(raw) > limit {
		return false
	}
	var ok bool
	var payload json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	if decodeReplyFields(dec, errAuditRedelivery, map[string]any{"ok": &ok, "result": &payload}) != nil || !ok {
		return false
	}
	var result modproto.RedeliveryAuditResponse
	dec = json.NewDecoder(bytes.NewReader(payload))
	return decodeReplyFields(dec, errAuditRedelivery, map[string]any{"attempted": &result.Attempted}) == nil && result.Attempted
}
