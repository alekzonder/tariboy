package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var errInvalidHandover = errors.New("invalid handover reply")

// StrictHandover validates complete replies for new importers. Scripts uses
// the original Client methods because earlier hosts omitted page fields.
type StrictHandover struct{ client *Client }

// NewStrictHandover uses the authenticated Client supplied in Env.Core.
// A different Core cannot guarantee that the wire reply was checked.
func NewStrictHandover(core Core) (*StrictHandover, error) {
	c, ok := core.(*Client)
	if !ok || c == nil || c.http == nil || c.http.Transport == nil {
		return nil, errors.New("strict handover requires a module client")
	}
	return &StrictHandover{client: c}, nil
}

// Handover reads a complete page. IsHandoverRestarted can apply to any page.
func (h *StrictHandover) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	return h.call(ctx, http.MethodGet, handoverPath(table, after, limit), after, limit)
}

// HandoverDone succeeds only when the core confirms completion.
func (h *StrictHandover) HandoverDone(ctx context.Context, table string) error {
	_, err := h.call(ctx, http.MethodPost, "handover/"+url.PathEscape(table)+"/done", 0, 0)
	return err
}

func (h *StrictHandover) call(ctx context.Context, method, path string, after int64, limit int) (modproto.HandoverResponse, error) {
	var zero modproto.HandoverResponse
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+modproto.APIPrefix+path, nil)
	if err != nil {
		return zero, errInvalidHandover
	}
	req.Header.Set("Authorization", "Bearer "+h.client.token)
	// RoundTrip never follows a redirect, including a POST to another route.
	resp, err := h.client.http.Transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return zero, &transportError{err: errors.New("handover request failed")}
	}
	defer resp.Body.Close()
	var body io.Reader = resp.Body
	var bounded *io.LimitedReader
	if resp.StatusCode != http.StatusOK || method == http.MethodPost {
		bounded = &io.LimitedReader{R: body, N: maxErrorBody + 1}
		body = bounded
	}
	env, valid := readHandoverReply(body)
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if !valid || (bounded != nil && bounded.N == 0) {
		return zero, errInvalidHandover
	}
	if resp.StatusCode != http.StatusOK {
		return zero, handoverFailure(resp.StatusCode, env)
	}
	fields, ok := env["result"].(map[string]any)
	if !ok || env["ok"] != true {
		return zero, errInvalidHandover
	}
	page, valid := handoverPage(fields, after, limit)
	if !valid || (method == http.MethodPost && !page.Done) {
		return zero, errInvalidHandover
	}
	return page, nil
}

func handoverPage(fields map[string]any, after int64, limit int) (modproto.HandoverResponse, bool) {
	var page modproto.HandoverResponse
	rows, haveRows := fields["rows"].([]any)
	done, haveDone := fields["done"].(bool)
	more, haveMore := fields["more"].(bool)
	cursor, _ := fields["next"].(json.Number)
	next, err := cursor.Int64()
	if !haveRows || !haveMore || !haveDone || err != nil || len(rows) > limit {
		return page, false
	}
	if value, present := fields["sequence"]; present {
		number, _ := value.(json.Number)
		sequence, err := number.Int64()
		if err != nil || sequence < 0 || after != 0 || done {
			return page, false
		}
		page.Sequence = &sequence
		delete(fields, "sequence")
	}
	if len(fields) != 4 {
		return page, false
	}
	page.Done, page.Next, page.More = done, next, more
	page.Rows = make([]map[string]any, len(rows))
	for i, value := range rows {
		row, _ := value.(map[string]any)
		if !validHandoverRow(row) {
			return page, false
		}
		page.Rows[i] = row
	}
	switch {
	case done:
		return page, len(rows) == 0 && next == 0 && !more
	case len(rows) == 0:
		return page, next == after && !more
	default:
		return page, next > after
	}
}

func validHandoverRow(row map[string]any) bool {
	seen := make(map[string]bool, len(row))
	for key, cell := range row {
		name := strings.ToLower(key)
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
		switch cell.(type) {
		case nil, string, json.Number:
		default:
			return false
		}
	}
	return len(row) != 0
}

// Never expose arbitrary codes, messages or details from a failed reply.
func handoverFailure(status int, env map[string]any) error {
	fields, ok := env["error"].(map[string]any)
	if !ok || env["ok"] != false {
		return errInvalidHandover
	}
	if details, present := fields["details"]; present {
		if _, ok := details.(map[string]any); !ok {
			return errInvalidHandover
		}
		delete(fields, "details")
	}
	message, _ := fields["message"].(string)
	code, _ := fields["code"].(string)
	expected := map[int]string{
		http.StatusBadRequest:          "bad_request",
		http.StatusUnauthorized:        "unauthorized",
		http.StatusForbidden:           "forbidden",
		http.StatusNotFound:            modproto.CodeNotFound,
		http.StatusConflict:            modproto.CodeHandoverRestarted,
		http.StatusInternalServerError: "internal",
		http.StatusServiceUnavailable:  "unavailable",
	}
	if len(fields) != 2 || strings.TrimSpace(message) == "" || code == "" || code != expected[status] {
		return errInvalidHandover
	}
	return &CoreError{Status: status, Code: code, Msg: "handover failed"}
}
