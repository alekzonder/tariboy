package modkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

var errEnvironmentUnavailable = errors.New("script environment unavailable")

// ScriptRuntime prepares a workflow script's directory and environment as the named agent.
// Only a *modproto.LaunchError confirms a setup failure.
func (c *Client) ScriptRuntime(ctx context.Context, name string) (cwd string, env []string, err error) {
	if name == "" {
		return "", nil, errors.New("missing script agent")
	}
	return c.environment(ctx, modproto.EnvironmentRequest{Scope: "agent", Agent: name})
}

// GlobalShellEnv prepares the global environment for workflow scripts.
func (c *Client) GlobalShellEnv(ctx context.Context) ([]string, error) {
	_, env, err := c.environment(ctx, modproto.EnvironmentRequest{Scope: "global"})
	return env, err
}

func (c *Client) environment(ctx context.Context, req modproto.EnvironmentRequest) (string, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	resp, err := c.postNoRedirect(ctx, "runtime/environment", req)
	var cwd string
	var env []string
	if err != nil {
		// Discard transport diagnostics as well as all remote error text.
		err = &transportError{err: errEnvironmentUnavailable}
	} else {
		cwd, env, err = readEnvironment(resp, req.Scope == "agent")
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	return cwd, env, err
}

func readEnvironment(resp *http.Response, agent bool) (string, []string, error) {
	defer resp.Body.Close()
	limit := maxErrorBody
	field, expected := "error", "false"
	switch resp.StatusCode {
	case http.StatusOK:
		limit = modproto.MaxEnvironmentResponseBytes
		field, expected = "result", "true"
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		// Only these statuses can confirm a setup failure.
	default:
		// Never read an upgraded connection outside the HTTP deadline.
		return "", nil, errEnvironmentUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return "", nil, &transportError{err: errEnvironmentUnavailable}
	}
	if len(raw) > limit || !utf8.Valid(raw) {
		return "", nil, errEnvironmentUnavailable
	}
	var ok, payload json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	fields := map[string]any{"ok": &ok, field: &payload}
	if decodeReplyFields(dec, errEnvironmentUnavailable, fields) != nil || string(ok) != expected {
		return "", nil, errEnvironmentUnavailable
	}
	dec = json.NewDecoder(bytes.NewReader(payload))
	if resp.StatusCode != http.StatusOK {
		return "", nil, environmentFailure(dec, resp.StatusCode, agent)
	}
	var result modproto.EnvironmentResponse
	if decodeReplyFields(dec, errEnvironmentUnavailable, map[string]any{"data": &result.Data}) != nil {
		return "", nil, errEnvironmentUnavailable
	}
	return unpackEnvironment(result.Data, agent)
}

func environmentFailure(dec *json.Decoder, status int, agent bool) error {
	var code, message string
	fields := map[string]any{"code": &code, "message": &message}
	// encoding/json replaces unpaired surrogate escapes with RuneError.
	if decodeReplyFields(dec, errEnvironmentUnavailable, fields) != nil ||
		strings.TrimSpace(message) == "" || strings.ContainsRune(message, utf8.RuneError) {
		return errEnvironmentUnavailable
	}
	switch {
	case status == http.StatusUnprocessableEntity && code == modproto.CodeLaunchFailed:
		return &modproto.LaunchError{Msg: "could not prepare script environment"}
	case agent && status == http.StatusNotFound && code == modproto.CodeAgentNotFound:
		return &modproto.LaunchError{Msg: "agent not found"}
	default:
		return errEnvironmentUnavailable
	}
}

func unpackEnvironment(data string, agent bool) (string, []string, error) {
	// Strict checks padding bits but still allows embedded CR and LF.
	if len(data) > base64.StdEncoding.EncodedLen(modproto.MaxEnvironmentBytes) || strings.ContainsAny(data, "\r\n") {
		return "", nil, errEnvironmentUnavailable
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(raw) > modproto.MaxEnvironmentBytes || len(raw) == 0 || raw[len(raw)-1] != 0 {
		return "", nil, errEnvironmentUnavailable
	}
	cwd, rest, _ := strings.Cut(string(raw), "\x00")
	if (agent && !filepath.IsAbs(cwd)) || (!agent && cwd != "") {
		return "", nil, errEnvironmentUnavailable
	}
	// A nil Cmd.Env would inherit the module's own environment.
	if rest == "" {
		return cwd, []string{}, nil
	}
	// Validate every entry and bound the count before allocating the list.
	entries := rest[:len(rest)-1]
	n := 0
	for kv := range strings.SplitSeq(entries, "\x00") {
		n++
		name, _, ok := strings.Cut(kv, "=")
		if n > modproto.MaxEnvironmentEntries || !ok || name == "" || slices.Contains(scriptproto.DaemonAccessEnv, name) {
			return "", nil, errEnvironmentUnavailable
		}
	}
	return cwd, strings.Split(entries, "\x00"), nil
}
