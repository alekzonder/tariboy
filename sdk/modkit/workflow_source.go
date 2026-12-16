package modkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const workflowSourcePath = "stores/workflow-source"

var (
	sourceID     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	errStoreBusy = errors.New("store busy")
)

// WorkflowSourceLease holds the Store catalog lock while the caller reads Path.
type WorkflowSourceLease struct {
	Path   string
	client *Client
	id     string
	held   *heldResponse
}

// OpenWorkflowSource waits for a registered Store source. Defer Close on success.
func (c *Client) OpenWorkflowSource(ctx context.Context, selector string) (*WorkflowSourceLease, error) {
	req := modproto.WorkflowSourceRequest{Selector: selector}
	for ctx.Err() == nil {
		var reply modproto.WorkflowSourceResponse
		held, err := c.openLease(ctx, workflowSourcePath, req, &reply, func() error {
			if !sourceID.MatchString(reply.ID) || !filepath.IsAbs(reply.Path) {
				return errors.New("invalid opening workflow source")
			}
			return nil
		})
		if err == errStoreBusy {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &WorkflowSourceLease{Path: reply.Path, client: c, id: reply.ID, held: held}, nil
	}
	return nil, &transportError{err: ctx.Err()}
}

// Only a complete busy response proves the core waited without acquiring a lease.
func workflowSourceConflict(resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	if err != nil {
		return &transportError{err: err}
	}
	if len(raw) > maxErrorBody {
		return &transportError{err: errors.New("oversize workflow source error")}
	}
	ce, valid := parseCoreError(resp.StatusCode, raw)
	if valid && ce.Code == "store_busy" {
		return errStoreBusy
	}
	return ce
}

// Check confirms ownership after capture and before publication.
func (l *WorkflowSourceLease) Check(ctx context.Context) error {
	if err := l.held.ctx.Err(); err != nil {
		return err
	}
	var ack modproto.WorkflowSourceCheckResponse
	path := workflowSourcePath + "/" + l.id + "/check"
	if err := l.client.leaseCall(ctx, path, modproto.WorkflowSourceCheckRequest{}, &ack); err != nil {
		return err
	}
	if ack.ID != l.id {
		return errors.New("wrong workflow source in acknowledgement")
	}
	return l.held.ctx.Err()
}

// Close releases the catalog lock. Concurrent calls are safe.
func (l *WorkflowSourceLease) Close() error { return l.held.close() }
