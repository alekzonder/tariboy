package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var errInvalidReferenceReply = errors.New("invalid agent reference reply")

// AgentReferences reads the module's complete set at a single version.
// A short page may be byte-limited. Only the exact total ends the read.
func (c *Client) AgentReferences(ctx context.Context) (modproto.AgentReferencePage, error) {
	var set modproto.AgentReferencePage
	for {
		q := url.Values{
			"offset": {strconv.Itoa(len(set.References))},
			"limit":  {strconv.Itoa(modproto.MaxAgentReferences)},
		}
		if set.Version != "" {
			q.Set("version", set.Version)
		}
		fields, err := c.referenceCall(ctx, http.MethodGet, "?"+q.Encode(), nil)
		if err != nil {
			return modproto.AgentReferencePage{}, err
		}
		if !appendReferencePage(&set, fields) {
			return modproto.AgentReferencePage{}, errInvalidReferenceReply
		}
		if int64(len(set.References)) == set.Total {
			return set, nil
		}
	}
}

// Grow only from validated pairs, never from a total supplied by the peer.
func appendReferencePage(set *modproto.AgentReferencePage, fields map[string]any) bool {
	version, _ := fields["version"].(string)
	refs, ok := fields["references"].([]any)
	number, _ := fields["total"].(json.Number)
	total, err := number.Int64()
	if len(fields) != 3 || !ok || len(refs) > modproto.MaxAgentReferences || err != nil || total < 0 ||
		!modproto.ValidAgentReferenceVersion(version) || version == "0" && total != 0 {
		return false
	}
	if set.Version == "" {
		set.Version, set.Total = version, total
		set.References = []modproto.AgentReference{}
	}
	remaining := total - int64(len(set.References))
	if set.Version != version || set.Total != total || int64(len(refs)) > remaining || remaining > 0 && len(refs) == 0 {
		return false
	}
	for _, value := range refs {
		row, _ := value.(map[string]any)
		name, _ := row["name"].(string)
		id, _ := row["incarnation"].(string)
		pair := modproto.AgentReference{Name: name, Incarnation: id}
		if len(row) != 2 || pair.Validate() != nil {
			return false
		}
		if n := len(set.References); n > 0 && set.References[n-1].Name >= name {
			return false
		}
		set.References = append(set.References, pair)
	}
	return true
}

// AgentReferenceBatch returns the longest prefix that fits a single PATCH.
// Call again on the remainder with the version confirmed by the previous PATCH.
func AgentReferenceBatch(req modproto.AgentReferencePatch) (modproto.AgentReferencePatch, error) {
	req = referenceArrays(req)
	pairs := req.Hold
	if len(req.Hold) == 0 {
		pairs = req.Release
	}
	budget := modproto.AgentReferencePatchBudget(req.Version)
	n := 0
	for _, pair := range pairs[:min(len(pairs), modproto.MaxAgentReferences)] {
		if pair.JSONSize() > budget {
			break
		}
		budget -= pair.JSONSize() + 1 // reserve the comma before the next pair
		n++
	}
	if n == 0 && len(pairs) > 0 {
		return modproto.AgentReferencePatch{}, modproto.ErrAgentReferenceTooLarge
	}
	if len(req.Hold) > 0 {
		req.Hold = pairs[:n:n]
	} else {
		req.Release = pairs[:n:n]
	}
	if err := req.Validate(); err != nil {
		return modproto.AgentReferencePatch{}, err
	}
	return req, nil
}

// Encode even the unused direction as an explicit empty array.
func referenceArrays(req modproto.AgentReferencePatch) modproto.AgentReferencePatch {
	if req.Hold == nil {
		req.Hold = []modproto.AgentReference{}
	}
	if req.Release == nil {
		req.Release = []modproto.AgentReference{}
	}
	return req
}

// PatchAgentReferences submits exactly one batch. Never retry a lost reply:
// the core may already have committed the change.
func (c *Client) PatchAgentReferences(ctx context.Context, req modproto.AgentReferencePatch) (modproto.AgentReferenceResult, error) {
	var zero modproto.AgentReferenceResult
	req = referenceArrays(req)
	if err := req.Validate(); err != nil {
		return zero, err
	}
	b, err := json.Marshal(req)
	if err != nil {
		return zero, err
	}
	fields, err := c.referenceCall(ctx, http.MethodPatch, "", bytes.NewReader(b))
	if err != nil {
		return zero, err
	}
	version, _ := fields["version"].(string)
	if len(fields) != 1 || !modproto.ValidAgentReferenceVersion(version) || version == "0" || version == req.Version {
		return zero, errInvalidReferenceReply
	}
	return modproto.AgentReferenceResult{Version: version}, nil
}

func (c *Client) referenceCall(ctx context.Context, method, query string, body io.Reader) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+modproto.APIPrefix+"agent-references"+query, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The Unix transport makes one attempt on the original route, without redirects.
	resp, err := c.http.Transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &transportError{err: errors.New("agent reference request failed")}
	}
	defer resp.Body.Close()
	limit := modproto.MaxAgentReferenceBytes
	if resp.StatusCode != http.StatusOK {
		limit = maxErrorBody
	}
	bounded := &io.LimitedReader{R: resp.Body, N: int64(limit) + 1}
	env, valid := readHandoverReply(bounded)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !valid || bounded.N == 0 {
		return nil, errInvalidReferenceReply
	}
	if resp.StatusCode != http.StatusOK {
		return nil, referenceFailure(method, resp.StatusCode, env)
	}
	fields, ok := env["result"].(map[string]any)
	if !ok || env["ok"] != true {
		return nil, errInvalidReferenceReply
	}
	return fields, nil
}

func referenceFailure(method string, status int, env map[string]any) error {
	fields, _ := env["error"].(map[string]any)
	if details, present := fields["details"]; present {
		if _, ok := details.(map[string]any); !ok {
			return errInvalidReferenceReply
		}
		delete(fields, "details")
	}
	message, _ := fields["message"].(string)
	code, _ := fields["code"].(string)
	if env["ok"] != false || len(fields) != 2 || strings.TrimSpace(message) == "" {
		return errInvalidReferenceReply
	}
	// Expose only recognized status/code pairs, never remote diagnostics.
	expected := map[int]string{
		http.StatusBadRequest:            "bad_request",
		http.StatusUnauthorized:          "unauthorized",
		http.StatusForbidden:             "forbidden",
		http.StatusNotFound:              modproto.CodeNotFound,
		http.StatusConflict:              modproto.CodeReferenceConflict,
		http.StatusRequestEntityTooLarge: "too_large",
		http.StatusInternalServerError:   "internal",
		http.StatusServiceUnavailable:    "unavailable",
	}
	if method == http.MethodPatch && (code == modproto.CodeAgentChanged || code == modproto.CodeAgentRemoving) {
		expected[http.StatusConflict] = code
	}
	if code == "" || code != expected[status] {
		return errInvalidReferenceReply
	}
	return &CoreError{Status: status, Code: code, Msg: "agent reference request failed"}
}
