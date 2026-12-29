package shim

import (
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

type processBatch struct {
	IterationID string          `json:"iteration_id"`
	Records     json.RawMessage `json:"records,omitempty"`
}

func (c *Client) Drain() json.RawMessage {
	var batch processBatch
	if c.IterationID == "" || c.call(telemetryMethod, nil, &batch) != nil || batch.IterationID != c.IterationID || len(batch.Records) > 64<<10 {
		return nil
	}
	return batch.Records
}

func processAction(method string) string {
	switch method {
	case MethodSendKeys:
		return "shim.process.send"
	case MethodResize:
		return "shim.process.resize"
	case MethodKill:
		return "shim.process.kill"
	}
	return ""
}

// Called only after serveConn verifies the iteration ID.
func dispatchProcess(h Handler, req Request) (any, *RPCError) {
	s, ok := h.(*processShim)
	if !ok || s.telemetry == nil {
		return dispatch(h, req)
	}
	if req.Method == telemetryMethod {
		return processBatch{IterationID: s.iterationID, Records: s.telemetry.Drain()}, nil
	}
	action := processAction(req.Method)
	if action == "" {
		return dispatch(h, req)
	}
	ctx := observe.Extract(context.Background(), req.Traceparent)
	_, end := s.telemetry.Begin(ctx, action)
	result, rpcErr := dispatch(h, req)
	if rpcErr != nil {
		end(rpcErr)
	} else {
		end(nil)
	}
	return result, rpcErr
}
