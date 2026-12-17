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
	srv := sessionServer{target: c.SessionTarget, listener: ln, cancelIteration: cancel}
	// A final notification can immediately follow a steering acknowledgment.
	defer func() {
		ln.Close()
		srv.replies.Lock()
		if srv.h != nil {
			srv.h.Close()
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
	h, err := harnesskit.Open(ctx, c.Config)
	if err != nil {
		return err
	}
	srv.replies.Lock()
	srv.h = h
	srv.replies.Unlock()
	defer context.AfterFunc(ctx, func() { h.Close() })()
	if c.Policy == "persistent" && h.Capabilities().Resume != harnesskit.Supported {
		return harnesskit.ErrUnsupported
	}
	if len(h.ID()) > 1024 {
		return harnesskit.ErrInvalid
	}
	res.SessionID = h.ID()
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
	err = h.Send(c.Prompt)
	if err != nil {
		if errors.Is(err, harnesskit.ErrRejected) || errors.Is(err, harnesskit.ErrInvalid) {
			res.Delivery, res.TerminationReason = "rejected", "prompt rejected"
		}
		return err
	}
	if c.Config.Harness == "codex" {
		res.TurnID, res.Delivery = h.Snapshot().TurnID, "accepted"
		if len(res.TurnID) > 1024 {
			res.TurnID = ""
		}
		if err = writeReport(c.Dir, "binding.json", res); err != nil {
			logShim(c.Dir, "could not save acceptance checkpoint")
		}
	}
	for range h.Events() {
		st := h.Snapshot()
		for _, p := range st.Permissions {
			logShim(c.Dir, "permission denied")
			if err = h.Respond(p.PermissionID, "deny"); err != nil {
				return err
			}
		}
		if st.RequestID == "" {
			break
		}
	}
	res.TerminationReason = h.Snapshot().Outcome
	switch res.TerminationReason {
	case "completed", "end_turn", "max_tokens", "max_turn_requests", "refusal":
		res.Delivery, res.ExitCode = "accepted", 0
	case "rejected":
		res.Delivery = "rejected"
	}
	return nil
}
