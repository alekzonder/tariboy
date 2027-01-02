package core

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

func (s *Threads) ListAgent(ctx context.Context, cwd, name string) ([]Thread, error) {
	return s.list(ctx, thread.Query{CWD: cwd, Agent: name})
}

// Page returns the newest matching threads before the supplied thread ID.
func (s *Threads) Page(ctx context.Context, p ThreadFilter) ([]Thread, error) {
	return s.list(ctx, thread.Query{CWD: p.CWD, Agent: p.Agent, Before: p.Before, Scope: p.Scope, Query: p.Query, Page: true})
}

func (s *Threads) reserve(ctx context.Context, tx *sql.Tx, a Agent, it *Iteration, parent string, change *EnvironmentChange) (*resourcePlan, error) {
	var instance string
	if err := storage.Scan(ctx, tx, agent.WithGrants(a.Name).Select("agents.instance"), &instance); err != nil {
		return nil, err
	}
	s.r.annotate(ctx, attribute.String("agent_instance_id", instance))
	var m thread.Metadata
	if it.ThreadID != "" {
		var err error
		m, err = thread.GetTx(ctx, tx, it.ThreadID)
		if err != nil {
			return nil, err
		}
		if m.RunID != "" || m.AgentInstance != instance || m.Harness != it.Harness || m.ExecutionMode != it.ExecutionMode || m.Digest != it.Digest || m.CWD != it.CWD && !harnesskit.ResumeAcrossCWD(it.Harness) {
			return nil, errors.New("incompatible thread, restore settings or reset the agent session")
		}
		if m.ArchivedAt != "" {
			if err := thread.SetArchived(ctx, tx, m.ID, false); err != nil {
				return nil, err
			}
		}
		it.SessionID = m.SessionID
	} else {
		it.ThreadID = "thread_" + uuid.NewString()
		m = thread.Metadata{ID: it.ThreadID, Agent: a.Name, AgentInstance: instance, CreatedAt: it.StartedAt, Digest: it.Digest, ParentThreadID: parent}
		if it.SessionPolicy == "persistent" && !harnesskit.DescribeMode(it.ExecutionMode).Session {
			a.CurrentThreadID = it.ThreadID
			if err := agent.Save(ctx, tx, a); err != nil {
				return nil, err
			}
		}
	}
	m.Config = ThreadConfig{Title: a.Name, Harness: a.Harness, CWD: it.CWD, ExecutionMode: a.ExecutionMode, PermissionMode: a.PermissionMode, Model: a.Model, Effort: a.Effort}
	m.RunID, m.IterationID = it.ID, it.ID
	m.ExitCode = nil
	m.Proxied = s.r.opts.Prepare != nil || s.r.opts.PrepareProxy != nil
	if err := thread.Save(ctx, tx, m); err != nil {
		return nil, err
	}
	plan, err := s.planResources(ctx, tx, Thread{Metadata: m}, change)
	if err != nil {
		return plan, err
	}
	return plan, writeResources(ctx, tx, m.ID, it.ID, plan.env)
}

// Publish context and accounting together. The iteration ID also identifies its one shim.
func (s *Threads) recordIteration(ctx context.Context, tx *sql.Tx, it Iteration) (Event, error) {
	m, err := thread.GetTx(ctx, tx, it.ThreadID)
	if err != nil {
		return Event{}, err
	}
	if m.Agent != it.Agent || m.RunID != it.ID {
		return Event{}, harnesskit.ErrBusy
	}
	s.r.annotate(ctx, attribute.String("agent_instance_id", m.AgentInstance))
	if it.Delivery == "accepted" || it.Status != "running" && s.processStarted(Thread{Metadata: m}) {
		if err := activateResources(ctx, tx, m.ID, it.ID); err != nil {
			return Event{}, err
		}
	}
	m.Status, m.Reason, m.UpdatedAt = it.Status, it.Reason, time.Now().UTC()
	if it.SessionID != "" {
		m.SessionID = it.SessionID
		if caps, e := harnesskit.Catalog(it.Harness, it.ExecutionMode); e == nil {
			m.Resume, m.History = caps.Resume, caps.History
		}
	}
	if it.Status != "running" {
		m.RunID, m.LastRunID, m.ExitCode = "", it.ID, &it.ExitCode
	}
	if err := thread.Save(ctx, tx, m); err != nil {
		return Event{}, err
	}
	return s.r.bus.Append(ctx, tx, "thread.changed", map[string]string{"id": m.ID, "status": m.Status})
}

// Iterations are published before proxy setup creates a socket. Once bound,
// a missing socket is a real failure. An opening shim reports ErrBusy.
func (s *Threads) openingAgent(ctx context.Context, id string, err error) bool {
	if errors.Is(err, harnesskit.ErrBusy) {
		return true
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	it, e := s.r.Iterations.Get(ctx, id)
	return e == nil && it.Status == "running" && it.Delivery == ""
}

func (s *Threads) snapshotAgent(ctx context.Context, t *Thread) error {
	if t.process() || t.Reason == "canceled" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	reply, err := s.r.spec(t.Agent, t.IterationID).Target().Call(ctx, shim.SessionRequest{Method: "status"})
	if s.openingAgent(ctx, t.IterationID, err) {
		t.Status = "starting"
	} else if err == nil {
		t.RequestID, t.Permissions = reply.RequestID, reply.Permissions
		t.Resume, t.History, t.Steering = reply.Resume, reply.History, reply.Steering
		if reply.NativeTitle != nil {
			t.NativeTitle = *reply.NativeTitle
		}
		if reply.State != "" {
			t.Status = reply.State
		}
	}
	return nil
}

func (s *Threads) sendAgent(ctx context.Context, t *Thread, p ThreadSend, principal, batchID string) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.agent", attribute.String("thread_id", t.ID), attribute.String("iteration_id", t.IterationID), attribute.String("agent_instance_id", t.AgentInstance))
	defer func() { end(err) }()
	if p.RunID == "" && t.RunID == "" {
		return errors.New("agent thread is idle")
	}
	if p.RunID == "" || p.RunID != t.RunID || t.Reason == "canceled" {
		return harnesskit.ErrBusy
	}
	if t.process() {
		if p.RequestID != "" || p.ClientRequestID != "" {
			return harnesskit.ErrUnsupported
		}
		return s.r.Iterations.Send(ctx, t.IterationID, p.Text)
	}
	if p.RequestID == "" {
		return harnesskit.ErrBusy
	}
	s.r.event(ctx, "delivery.steer")
	q := shim.SessionRequest{Method: "steer", Text: p.Text, ClientRequestID: p.ClientRequestID, RequestID: p.RequestID}
	if batchID != "" {
		// Iteration shims acknowledge a successful steer without echoing its ID.
		_, err := s.deliverAttachments(ctx, t, q, principal, batchID, nil)
		return err
	}
	_, err = s.deliver(ctx, t, s.r.spec(t.Agent, t.IterationID).Target(), q)
	return err
}

// Accounting resolves the original owners of agent traffic without issuing a new lease.
func (s *Threads) Accounting(ctx context.Context, id string) (string, []string, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil || m.Agent == "" {
		return "", nil, err
	}
	ids, err := s.r.Iterations.store.ThreadIDs(ctx, m.Agent, id)
	return m.Agent, ids, err
}
