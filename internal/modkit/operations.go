package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// OperationLease keeps a module's build alive through its opening response.
type OperationLease struct {
	Started modproto.OperationStarted

	client *Client
	id     int64
	kind   string
	done   chan struct{}
	close  func() error
}

// OpenOperation starts a build under the module's lifetime context. The caller
// should defer Close as soon as the lease is returned.
func (c *Client) OpenOperation(ctx context.Context, req modproto.OperationCreateRequest) (*OperationLease, error) {
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(callTimeout, cancel)
	body, err := c.postOperation(ctx, "", req)
	var dec *json.Decoder
	var started modproto.OperationStarted
	if err == nil {
		dec = json.NewDecoder(body)
		err = decodeOperation(dec, &started)
		op := started.Operation
		if err == nil && (op.ID <= 0 || op.Kind != req.Kind || op.Status != "running") {
			err = errors.New("invalid opening operation")
		}
	}
	// The deadline covers the first complete envelope only, even on a quiet build.
	if !timer.Stop() {
		err = &transportError{err: context.DeadlineExceeded}
	} else if err == nil && ctx.Err() != nil {
		err = &transportError{err: ctx.Err()}
	}
	if err != nil {
		cancel()
		if body != nil {
			body.Close()
		}
		return nil, err
	}
	lease := &OperationLease{
		Started: started, client: c, id: started.Operation.ID, kind: req.Kind,
		done: make(chan struct{}),
		close: sync.OnceValue(func() error {
			cancel()
			return body.Close()
		}),
	}
	go lease.monitor(io.MultiReader(dec.Buffered(), body))
	return lease, nil
}

func (l *OperationLease) monitor(stream io.Reader) {
	defer close(l.done)
	defer l.Close()
	// The encoder may leave one newline. Any other byte, EOF or error ends the lease.
	var b [1]byte
	if _, err := io.ReadFull(stream, b[:]); err == nil && b[0] == '\n' {
		_, _ = io.ReadFull(stream, b[:])
	}
}

// Done closes when the opening stream ends. Only Finish confirms an outcome.
func (l *OperationLease) Done() <-chan struct{} { return l.done }

// Close releases the opening response. It is safe to call more than once.
func (l *OperationLease) Close() error { return l.close() }

// Append writes one log line to this build.
func (l *OperationLease) Append(ctx context.Context, line string) error {
	var ack modproto.OperationAppendResponse
	if err := l.call(ctx, "log", modproto.OperationAppendRequest{Line: line}, &ack); err != nil {
		return err
	}
	if ack.ID != l.id {
		return errors.New("wrong operation in log acknowledgement")
	}
	return nil
}

// Finish reports one outcome and returns its stored operation. The opening
// stream can end while this request is still reading the reply.
func (l *OperationLease) Finish(ctx context.Context, req modproto.OperationFinishRequest) (modproto.OperationStarted, error) {
	var reply modproto.OperationStarted
	if err := l.call(ctx, "finish", req, &reply); err != nil {
		return modproto.OperationStarted{}, err
	}
	op := reply.Operation
	matches := op.Status == "succeeded" && req.WorkflowResult != nil && op.ErrorCode == "" && op.ErrorMessage == ""
	if f := req.Failure; f != nil {
		matches = op.Status == "failed" && req.WorkflowResult == nil && op.ErrorCode == f.Code && op.ErrorMessage == f.Message
	}
	if !matches || op.ID != l.id || op.Kind != l.kind || op.ImageResult != nil || !reflect.DeepEqual(op.WorkflowResult, req.WorkflowResult) {
		return modproto.OperationStarted{}, errors.New("unexpected operation outcome")
	}
	return reply, nil
}

func (l *OperationLease) call(ctx context.Context, action string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	body, err := l.client.postOperation(ctx, fmt.Sprintf("/%d/%s", l.id, action), in)
	if err != nil {
		return err
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	if err := decodeOperation(dec, out); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return errors.New("extra operation reply")
		}
		return &transportError{err: err}
	}
	return nil
}

func (c *Client) postOperation(ctx context.Context, suffix string, in any) (io.ReadCloser, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://core"+modproto.APIPrefix+"operations"+suffix, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	// RoundTrip avoids redirect handling. A lost reply may already have committed.
	resp, err := c.http.Transport.RoundTrip(req)
	if err != nil {
		return nil, &transportError{err: err}
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, decodeCoreError(resp)
	}
	return resp.Body, nil
}

func decodeOperation(dec *json.Decoder, out any) error {
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := dec.Decode(&env); err != nil {
		return &transportError{err: fmt.Errorf("read answer: %w", err)}
	}
	if !env.OK || env.Error != nil || len(env.Result) == 0 {
		return errors.New("invalid operation reply")
	}
	return json.Unmarshal(env.Result, out)
}
