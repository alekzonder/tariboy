package modkit

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// OperationLease keeps a module's build alive through its opening response.
type OperationLease struct {
	Started modproto.OperationStarted

	client *Client
	id     int64
	kind   string
	held   *heldResponse
}

// OpenOperation starts a build under the module's lifetime context. The caller
// should defer Close as soon as the lease is returned.
func (c *Client) OpenOperation(ctx context.Context, req modproto.OperationCreateRequest) (*OperationLease, error) {
	var started modproto.OperationStarted
	held, err := c.openLease(ctx, "operations", req, &started, func() error {
		op := started.Operation
		if op.ID <= 0 || op.Kind != req.Kind || op.Status != "running" {
			return errors.New("invalid opening operation")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &OperationLease{Started: started, client: c, id: started.Operation.ID, kind: req.Kind, held: held}, nil
}

// Done closes when the opening stream ends. Only Finish confirms an outcome.
func (l *OperationLease) Done() <-chan struct{} { return l.held.done }

// Close releases the opening response. It is safe to call more than once.
func (l *OperationLease) Close() error { return l.held.close() }

// Append writes one log line to this build.
func (l *OperationLease) Append(ctx context.Context, line string) error {
	var ack modproto.OperationAppendResponse
	path := fmt.Sprintf("operations/%d/log", l.id)
	if err := l.client.leaseCall(ctx, path, modproto.OperationAppendRequest{Line: line}, &ack); err != nil {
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
	path := fmt.Sprintf("operations/%d/finish", l.id)
	if err := l.client.leaseCall(ctx, path, req, &reply); err != nil {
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
