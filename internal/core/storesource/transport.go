package storesource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Match the gateway's service timeout for short calls only.
const serviceTimeout = 30 * time.Second

func (s *Source) live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.pin.Alive() {
		return modproto.ModuleUnavailable("stores")
	}
	return nil
}

func (s *Source) post(ctx context.Context, path string, in any) (*http.Response, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if len(raw) > modproto.MaxServiceRequestBody {
		return nil, errors.New("store source request too large")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://module"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modproto.HeaderCaller, "core")
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	// A fresh HTTP/1 connection for every call. RoundTrip never follows
	// redirects and the pinned dialer is the only source of connections.
	tr := http.Transport{DisableCompression: true, DisableKeepAlives: true, DialContext: s.dial}
	return tr.RoundTrip(req)
}

func (s *Source) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := s.pin.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	// Bound a stalled request write independently of catalog lock wait and Git.
	if err := conn.SetWriteDeadline(time.Now().Add(serviceTimeout)); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (s *Source) control(ctx context.Context, path string) error {
	call, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	stop := context.AfterFunc(s.pin.Context(), cancel)
	defer stop()
	resp, err := s.post(call, path, s.id)
	if err != nil {
		return err
	}
	var ack storeproto.SourceID
	err = decodeReply(resp, &ack)
	if lost := s.live(call); lost != nil {
		return lost
	}
	if err != nil {
		return err
	}
	if ack != s.id {
		return errors.New("wrong Store source acknowledgement")
	}
	return nil
}

func hasMedia(resp *http.Response, media string) bool {
	enc := resp.Header.Values("Content-Encoding")
	return len(resp.Header.Values("Content-Type")) == 1 && strings.EqualFold(resp.Header.Get("Content-Type"), media) &&
		(len(enc) == 0 || len(enc) == 1 && strings.EqualFold(enc[0], "identity"))
}

func decodeReply(resp *http.Response, ack *storeproto.SourceID) error {
	defer resp.Body.Close()
	if !hasMedia(resp, "application/json") {
		return errors.New("invalid Store response content type")
	}
	if resp.StatusCode != http.StatusOK && (resp.StatusCode < 400 || resp.StatusCode > 599) {
		return fmt.Errorf("unexpected Store source status %d", resp.StatusCode)
	}
	const limit = modproto.MaxServiceErrorBody
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit || !modproto.ValidUnicodeJSON(raw) {
		return errors.New("invalid Store source reply")
	}
	if resp.StatusCode != http.StatusOK {
		err := modproto.DecodeServiceError(raw, resp.StatusCode)
		if se, ok := errors.AsType[*modproto.ServiceError](err); ok && (strings.TrimSpace(se.Msg) == "" || strings.TrimSpace(se.Code) == "") {
			return errors.New("incomplete Store source error")
		}
		return err
	}
	return modproto.DecodeServiceResult(raw, ack)
}
