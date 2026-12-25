package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP status %d", e.Status) }

// Keep HTTP status errors distinguishable even through the RPC and WS clients.
type statusTransport struct{ http.RoundTripper }

func (t statusTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	if err == nil && res.StatusCode != http.StatusSwitchingProtocols && (res.StatusCode < 200 || res.StatusCode >= 300) {
		res.Body.Close()
		return nil, &HTTPError{res.StatusCode}
	}
	return res, err
}

func (s *account) checkError(err error) error {
	if e, ok := errors.AsType[*HTTPError](err); ok && (e.Status == 401 || e.Status == 403) {
		if s.c.replace(s, "") != nil {
			for _, w := range s.subscriptions() {
				go s.fail(w, err)
			}
		}
	}
	return err
}

func (s *account) request(ctx context.Context, path string, body []byte, result any) error {
	method, limit := http.MethodPost, rpckit.MaxMessageSize
	if body == nil {
		method, limit = http.MethodGet, 16<<20
	}
	if len(body) > limit {
		return rpckit.ErrTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, method, s.c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header = s.rpc.Header.Clone()
	if path == "/ws-ticket" {
		req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.do(req, result, limit)
}

func (s *account) do(req *http.Request, result any, limit int) error {
	res, err := s.c.client.Do(req)
	if err != nil {
		return s.checkError(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return rpckit.ErrTooLarge
	}
	if s.ctx.Err() != nil {
		return net.ErrClosed
	}
	if result == nil {
		result = new(json.RawMessage)
	}
	return json.Unmarshal(data, result)
}

// UploadThreadAttachments streams the supplied readers in metadata order.
// Callers retain ownership of the readers.
func (c *Connection) UploadThreadAttachments(ctx context.Context, metadata any, files []io.Reader, result any) error {
	s, err := c.current()
	if err != nil {
		return err
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	if len(data) > 8<<10 || len(files) > 8 {
		return rpckit.ErrTooLarge
	}
	var headers bytes.Buffer
	writer := multipart.NewWriter(&headers)
	if err := writer.WriteField("metadata", string(data)); err != nil {
		return err
	}
	// Interleave generated boundaries and caller streams without a writer goroutine.
	var parts []io.Reader
	for _, file := range files {
		if file == nil {
			return errors.New("missing file reader")
		}
		if _, err := writer.CreateFormFile("file", "file"); err != nil {
			return err
		}
		parts = append(parts, bytes.NewReader(headers.Bytes()), file)
		headers = bytes.Buffer{}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	parts = append(parts, &headers)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/thread-attachments", io.MultiReader(parts...))
	if err != nil {
		return err
	}
	req.Header = s.rpc.Header.Clone()
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return s.do(req, result, rpckit.MaxMessageSize)
}

var moduleDocument = regexp.MustCompile(`^/api/modules/([a-z][a-z0-9_-]{0,62})/openrpc[.]json$`)

// Document fetches a public API document without performing RPC discovery.
func (c *Connection) Document(ctx context.Context, path string, result any) error {
	switch path {
	case "/openrpc.json", "/openapi.json", "/api/core/openrpc.json":
	default:
		m := moduleDocument.FindStringSubmatch(path)
		if m == nil || m[1] == "rpc" || m[1] == "core" || m[1] == "daemon" {
			return errors.New("invalid API document path")
		}
	}
	s, err := c.current()
	if err != nil {
		return err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	return s.request(ctx, path, nil, result)
}

// HTTP handles generated account calls independently of catalog discovery.
func (c *Connection) HTTP(ctx context.Context, path string, params, result any) error {
	path = "/" + strings.TrimPrefix(path, "/")
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	s, err := c.current()
	if path == "/login" {
		if !c.session {
			return ErrCredentials
		}
		if s == nil {
			return net.ErrClosed
		}
		s = c.replace(s, "")
		if s == nil {
			return net.ErrClosed
		}
	} else if path != "/auth" && path != "/ws-ticket" && path != "/thread-attachments/info" {
		return errors.New("unsupported HTTP operation")
	} else if err != nil {
		return err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	var action struct{ Action string }
	if err := json.Unmarshal(body, &action); err != nil {
		return err
	}
	var raw json.RawMessage
	err = s.request(ctx, path, body, &raw)
	if path == "/auth" && (action.Action == "logout" || action.Action == "password.change" && err == nil) {
		c.replace(s, "")
	}
	if err != nil {
		return err
	}
	if path == "/login" {
		var login struct{ Token string }
		if json.Unmarshal(raw, &login) != nil || !tokenPattern.MatchString(login.Token) {
			return ErrCredentials
		}
		if c.replace(s, login.Token) == nil {
			return net.ErrClosed
		}
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(raw, result)
}
