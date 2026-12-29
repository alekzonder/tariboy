package shim

import (
	"context"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func runIterationSession(ctx context.Context, c SessionConfig) error {
	res := IterationResult{IterationID: c.Run, ExitCode: -1, Delivery: "unsent", TerminationReason: "session startup failed"}
	logShim(c.Dir, "opening session")
	err := iterationTurn(ctx, c, &res)
	if errors.Is(err, harnesskit.ErrSessionLost) {
		res.TerminationReason = "session lost"
	}
	if errors.Is(err, harnesskit.ErrUnsupported) {
		res.TerminationReason = "unsupported session settings or capability"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.ExitCode, res.TerminationReason = -1, "hard_timeout"
	}
	if res.TerminationReason == "failed" && res.ErrorCode != "" {
		logShim(c.Dir, "%s", Diagnostic(res.ErrorCode, res.ErrorMessage))
	} else {
		res.ErrorCode, res.ErrorMessage = "", ""
	}
	res.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
	logShim(c.Dir, "delivery %s exit %d %s", res.Delivery, res.ExitCode, res.TerminationReason)
	return writeResult(c.Dir, &res)
}

func iterationTurn(ctx context.Context, c SessionConfig, res *IterationResult) error {
	ln, err := listenSession(c.Socket)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var h harnesskit.Harness
	ctx, b := c.Telemetry.open(ctx)
	srv := sessionServer{telemetry: b, target: c.SessionTarget, listener: ln, iteration: ctx, cancelIteration: cancel}
	// A final notification can immediately follow a steering acknowledgment.
	defer func() {
		ln.Close()
		srv.replies.Lock()
		srv.h = nil
		if h != nil {
			h.Close()
		}
		srv.replies.Unlock()
	}()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handle(conn)
		}
	}()
	c.Config.Iteration = true
	h, err = srv.start(ctx, c.Config)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { h.Close() })()
	if c.Policy == "persistent" && h.Capabilities().Resume != harnesskit.Supported {
		return harnesskit.ErrUnsupported
	}
	id := h.Status().SessionID
	if id == "" || len(id) > 1024 {
		return harnesskit.ErrInvalid
	}
	res.SessionID = id
	// A crash after this point can mean the first prompt was delivered.
	res.Delivery = "pending"
	if err = writeReport(c.Dir, "binding.json", res); err != nil {
		res.Delivery = "unsent"
		return err
	}
	if err = ctx.Err(); err != nil {
		res.Delivery = "unsent"
		return err
	}
	res.Delivery, res.TerminationReason = "unknown", "delivery uncertain"
	sendCtx, end := b.Begin(ctx, "shim.harness.send")
	if b != nil {
		srv.turn.start(sendCtx, b, 0, "")
	}
	err = h.Send(c.Prompt)
	end(err)
	if err != nil {
		srv.turn.finish(err)
		if errors.Is(err, harnesskit.ErrRejected) || errors.Is(err, harnesskit.ErrInvalid) {
			res.Delivery, res.TerminationReason = "rejected", "prompt rejected"
		}
		return err
	}
	if st := h.Status(); st.Accepted && h.Capabilities().AcceptsOnStart {
		res.TurnID, res.Delivery = st.TurnID, "accepted"
		if len(res.TurnID) > 1024 {
			res.TurnID = ""
		}
		if err = writeReport(c.Dir, "binding.json", res); err != nil {
			logShim(c.Dir, "could not save acceptance checkpoint")
		}
	}
	srv.replies.Lock()
	srv.h = h
	srv.replies.Unlock()
	err = waitIterationTurn(h, c.Dir, res, &srv)
	if err != nil {
		srv.turn.finish(err)
	} else {
		srv.turn.finish(turnError(res.TerminationReason))
	}
	return err
}

func waitIterationTurn(h harnesskit.Harness, dir string, res *IterationResult, log interface{ add(harnesskit.Event) }) error {
	ask := h.Capabilities().PermissionMode == "ask"
	for event := range h.Events() {
		log.add(event)
		if event.Kind == "started" {
			continue
		}
		st := h.Status()
		if !ask {
			for _, p := range st.Permissions {
				logShim(dir, "permission denied")
				if err := h.Respond(p.PermissionID, "deny"); err != nil {
					return err
				}
			}
		}
		if st.RequestID == "" {
			break
		}
	}
	st := h.Status()
	if st.Accepted {
		res.Delivery = "accepted"
	}
	res.TerminationReason = st.Outcome
	res.ErrorCode, res.ErrorMessage = st.ErrorCode, st.ErrorMessage
	switch res.TerminationReason {
	case "completed", "end_turn":
		res.ExitCode = 0
	case "rejected":
		res.Delivery = "rejected"
	}
	return nil
}
