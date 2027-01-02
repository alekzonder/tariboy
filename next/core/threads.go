package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

type ThreadConfig = thread.Config
type Thread struct {
	CanFork       bool               `json:"can_fork,omitempty"`
	HistoryAction string             `json:"history_action,omitempty"`
	Steering      harnesskit.Support `json:"steering,omitempty"`
	thread.Metadata
	RequestID   string             `json:"request_id,omitempty"`
	Permissions []harnesskit.Event `json:"permissions,omitempty"`
}

// CanReadHistory reports whether the bound session allows a history request.
func (t Thread) CanReadHistory() bool {
	return t.sessionConfig().CanReadHistory(t.History, t.RunID != "")
}

func (t Thread) sessionConfig() harnesskit.Config {
	c := native(t.Config, t.SessionID)
	c.Iteration = t.Agent != ""
	return c
}

func (t Thread) withActions() Thread {
	c := t.sessionConfig()
	t.CanFork = c.CanFork(t.Status, t.RunID != "")
	t.HistoryAction = c.HistoryAction(t.History, t.RunID != "", t.RequestID != "")
	return t
}

type ThreadBatch struct {
	RunID  string             `json:"run_id"`
	Seq    uint64             `json:"seq"`
	Gap    bool               `json:"gap"`
	Events []harnesskit.Event `json:"events"`
}
type Threads struct {
	cache      harnesskit.HistoryCache
	r          *Runtime
	store      *thread.Store
	busy       sync.Map
	refreshing sync.Map // thread ID to completion channel for the single poller
	observed   sync.Map // run ID to last published request and pending permission IDs
	life       sync.RWMutex
	stopped    bool
}

func (s *Threads) save(ctx context.Context, t *Thread) error {
	return s.saveWithResources(ctx, t, nil)
}

func (s *Threads) saveWithResources(ctx context.Context, t *Thread, plan *resourcePlan) error {
	var started string
	if t.Status == "ready" || t.Status == "running" {
		started = t.RunID
	}
	return s.saveThread(ctx, t, plan, started)
}

func (s *Threads) saveThread(ctx context.Context, t *Thread, plan *resourcePlan, started string) error {
	t.UpdatedAt = time.Now().UTC()
	var event Event
	err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := thread.Save(ctx, tx, t.Metadata); err != nil {
			return err
		}
		if plan != nil {
			if err := writeResources(ctx, tx, t.ID, t.RunID, plan.env); err != nil {
				return err
			}
		} else if started != "" {
			if err := activateResources(ctx, tx, t.ID, started); err != nil {
				return err
			}
		}
		var err error
		event, err = s.r.bus.Append(ctx, tx, "thread.changed", map[string]string{"id": t.ID, "status": t.Status})
		return err
	})
	if err == nil {
		s.r.bus.Notify(event)
		s.r.opts.Logger.InfoContext(ctx, "thread changed", "component", "core.thread", "thread_id", t.ID, "run_id", t.RunID, "thread_status", t.Status)
	}
	return err
}

func native(c ThreadConfig, id string) harnesskit.Config {
	return harnesskit.Config{Mode: c.ExecutionMode, CWD: c.CWD, Harness: c.Harness, Model: c.Model, Effort: c.Effort, PermissionMode: c.PermissionMode, HarnessOptions: c.HarnessOptions, SessionID: id}
}
func (s *Threads) validate(ctx context.Context, in *ThreadConfig, checkPermission bool) error {
	if in.ExecutionMode == "" {
		in.ExecutionMode = "session"
	}
	cfg := native(*in, "")
	cfg.Env = s.r.opts.Environment
	if checkPermission {
		caps, err := cfg.PermissionCatalog(ctx)
		if err != nil {
			return err
		}
		subject := harnesskit.Thread
		if !harnesskit.DescribeMode(in.ExecutionMode).Send {
			subject = harnesskit.Agent
		}
		mode, err := harnesskit.ResolvePermission(subject, in.PermissionMode, caps)
		if err != nil {
			return err
		}
		in.PermissionMode = string(mode)
		cfg.PermissionMode = in.PermissionMode
	} else {
		cfg.PermissionMode = ""
	}
	if err := cfg.Validate(ctx); err != nil {
		return err
	}
	in.CWD = filepath.Clean(in.CWD)
	info, err := os.Stat(in.CWD)
	if err != nil || !info.IsDir() {
		return harnesskit.ErrInvalid
	}
	return nil
}
func (s *Threads) Create(ctx context.Context, in ThreadConfig) (Thread, error) {
	return s.CreateWithEnvironment(ctx, in, nil)
}

func (s *Threads) CreateWithEnvironment(ctx context.Context, in ThreadConfig, change *EnvironmentChange) (t Thread, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.create")
	defer func() { end(err) }()
	if err := s.validate(ctx, &in, true); err != nil {
		return Thread{}, err
	}
	t = Thread{Metadata: thread.Metadata{Config: in, ID: "thread_" + uuid.NewString(), CreatedAt: time.Now().UTC(), Status: "new", Resume: harnesskit.Unknown, History: harnesskit.Unknown}}
	s.r.annotate(ctx, attribute.String("thread_id", t.ID))
	if change != nil {
		p, err := s.prepareChange(ctx, &t, change)
		if err != nil {
			return Thread{}, err
		}
		err = s.saveWithResources(ctx, &t, p)
		return t, err
	}
	err = s.save(ctx, &t)
	return t.withActions(), err
}

func (s *Threads) Get(ctx context.Context, id string) (Thread, error) {
	m, err := s.store.Get(ctx, id)
	t := Thread{Metadata: m}
	if err == nil && t.RunID != "" {
		err = s.snapshot(ctx, &t)
	}
	return t.withActions(), err
}

func (s *Threads) List(ctx context.Context, cwd string) ([]Thread, error) {
	return s.list(ctx, thread.Query{CWD: cwd})
}

func (s *Threads) list(ctx context.Context, q thread.Query) ([]Thread, error) {
	used := 1
	if q.CWD != "" {
		if !filepath.IsAbs(q.CWD) {
			return nil, harnesskit.ErrInvalid
		}
		q.CWD = filepath.Clean(q.CWD)
	}
	list, err := s.store.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Thread, 0, len(list))
	for _, m := range list {
		t := Thread{Metadata: m}
		if t.RunID != "" {
			if err := s.snapshot(ctx, &t); err != nil {
				return nil, err
			}
		}
		t = t.withActions()
		// Live permissions may grow beyond the stored page size.
		if q.Page {
			raw, err := json.Marshal(t)
			if err != nil {
				return nil, err
			}
			used += len(raw) + 1
			if used > storage.PageBytes {
				if len(out) == 0 {
					return nil, rpckit.ErrTooLarge
				}
				break
			}
		}
		out = append(out, t)
	}
	return out, nil
}

type threadOperation struct {
	done          chan struct{}
	history       bool
	paged         bool
	cursor, next  string
	scope, native string
	target        *shim.SessionTarget
	run           string
	events        []harnesskit.Event
	err           error
}

// Mutations never queue behind other mutations. Native history is exclusive,
// but readers can share a snapshot and cannot cause an idle send to fail.
func (s *Threads) acquire(ctx context.Context, id string, op *threadOperation) (*threadOperation, error) {
	op.done = make(chan struct{})
	for {
		current, loaded := s.busy.LoadOrStore(id, op)
		if !loaded {
			return op, nil
		}
		active, ok := current.(*threadOperation)
		if !ok || (!active.history && !op.history) {
			return nil, harnesskit.ErrBusy
		}
		if err := s.waitThread(ctx, "core.thread.history_wait", id, active.done); err != nil {
			return nil, err
		}
		if active.history && op.history && active.run == op.run && active.paged == op.paged && active.cursor == op.cursor && !errors.Is(active.err, context.Canceled) {
			return active, nil
		}
	}
}

func (s *Threads) waitThread(ctx context.Context, name, id string, done <-chan struct{}) (err error) {
	ctx, end := s.r.begin(ctx, name, attribute.String("thread_id", id))
	defer func() { end(err) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func (s *Threads) release(id string, op *threadOperation) {
	s.busy.Delete(id)
	close(op.done)
}

func (s *Threads) change(ctx context.Context, id string, fn func(context.Context, *Thread) error) error {
	op, err := s.acquire(ctx, id, &threadOperation{})
	if err != nil {
		return err
	}
	defer s.release(id, op)
	return s.withThread(ctx, id, false, fn)
}

func (s *Threads) withThread(ctx context.Context, id string, refresh bool, fn func(context.Context, *Thread) error) error {
	s.life.RLock()
	defer s.life.RUnlock()
	if s.stopped || s.r.lifetime.Err() != nil {
		return context.Canceled
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.r.lifetime, cancel)()
	if refresh {
		done := make(chan struct{})
		// Publish before checking busy so a racing change waits or we skip.
		s.refreshing.Store(id, done)
		defer close(done)
		defer s.refreshing.Delete(id)
		if _, busy := s.busy.Load(id); busy {
			return nil
		}
	} else if done, ok := s.refreshing.Load(id); ok {
		if err := s.waitThread(ctx, "core.thread.refresh_wait", id, done.(chan struct{})); err != nil {
			return err
		}
	}
	readCtx := ctx
	var end func(error)
	if !refresh {
		readCtx, end = s.r.begin(ctx, "core.thread.read", attribute.String("thread_id", id))
	}
	m, err := s.store.Get(readCtx, id)
	if end != nil {
		end(err)
	}
	if err != nil {
		return err
	}
	t := Thread{Metadata: m}
	if t.Agent == "" && t.RunID != "" {
		active, err := s.active(t)
		if err != nil {
			return err
		}
		if !active {
			if err = s.finish(ctx, &t); err != nil {
				return err
			}
		}
	}
	return fn(ctx, &t)
}

func (s *Threads) Update(ctx context.Context, id string, in ThreadConfig) (Thread, error) {
	return s.update(ctx, id, func(ThreadConfig) ThreadConfig { return in })
}
func (s *Threads) update(ctx context.Context, id string, merge func(ThreadConfig) ThreadConfig) (updated Thread, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.update", attribute.String("thread_id", id))
	defer func() { end(err) }()
	err = s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		if t.Agent != "" {
			return harnesskit.ErrUnsupported
		}
		if t.ArchivedAt != "" {
			return errArchived
		}
		in := merge(t.Config)
		if in.ExecutionMode == "" {
			in.ExecutionMode = t.ExecutionMode
		}
		if in.ExecutionMode != t.ExecutionMode {
			return errors.New("changing execution mode requires a new thread")
		}
		if err := s.validate(ctx, &in, in.Harness != t.Harness || in.PermissionMode != t.PermissionMode || !reflect.DeepEqual(in.HarnessOptions, t.HarnessOptions)); err != nil {
			return err
		}
		if t.SessionID != "" && (in.CWD != t.CWD || in.Harness != t.Harness) {
			return errors.New("changing harness or cwd requires a new thread")
		}
		if t.RunID != "" {
			if t.SessionID == "" {
				return harnesskit.ErrBusy
			}
			current := t.Config
			current.Title = in.Title
			if !reflect.DeepEqual(in, current) {
				return errors.New("unload the thread before changing harness settings")
			}
		}
		t.Config = in
		if err := s.save(ctx, t); err != nil {
			return err
		}
		updated = t.withActions()
		return nil
	})
	return updated, err
}

func (s *Threads) Send(ctx context.Context, id, text string) error {
	_, err := s.SendRequest(ctx, ThreadSend{ID: id, Text: text})
	return err
}

// SendRequest correlates one input with its live event. Reusing an ID sends again.
func (s *Threads) SendRequest(ctx context.Context, p ThreadSend) (ThreadSendAck, error) {
	return s.sendRequest(ctx, p, "", "")
}

func (s *Threads) sendRequest(ctx context.Context, p ThreadSend, principal, batchID string) (ack ThreadSendAck, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.send", attribute.String("thread_id", p.ID))
	defer func() { end(err) }()

	if p.Text == "" || len(p.ClientRequestID) > 128 {
		return ack, harnesskit.ErrInvalid
	}
	err = s.change(ctx, p.ID, func(ctx context.Context, t *Thread) error {
		if err := s.checkChange(ctx, *t, &p); err != nil {
			return err
		}
		if batchID != "" && t.process() {
			return ErrAttachmentConflict
		}
		if t.Agent != "" {
			s.r.annotate(ctx, attribute.String("agent_instance_id", t.AgentInstance), attribute.String("iteration_id", t.IterationID))
			if err := s.sendAgent(ctx, t, p, principal, batchID); err != nil {
				return err
			}
			ack.ClientRequestID = p.ClientRequestID
			return nil
		}
		if t.process() {
			return s.sendProcess(ctx, t, p)
		}
		steer := p.RunID != "" || p.RequestID != ""
		if steer {
			s.r.event(ctx, "delivery.steer")
			if t.RunID == "" || p.RunID != t.RunID || p.RequestID == "" {
				return harnesskit.ErrBusy
			}
		} else {
			s.r.event(ctx, "delivery.send")
		}
		q := shim.SessionRequest{Method: "send", Text: p.Text, ClientRequestID: p.ClientRequestID, RequestID: p.RequestID}
		if t.SessionID == "" && t.Title == "" && t.NativeTitle == "" {
			q.TitleBytes = len(p.Text)
		}
		if steer {
			q.Method = "steer"
		} else if batchID != "" {
			q.Method = "send-idle"
		} else if p.ClientRequestID != "" {
			// A surviving older shim must reject the command before writing uncorrelated input.
			q.Method = "send-request"
		}
		var reply shim.SessionReply
		var err error
		if batchID != "" {
			reply, err = s.deliverAttachments(ctx, t, q, principal, batchID, p.Environment)
		} else if err = s.ensure(ctx, t, p.Environment); err == nil {
			reply, err = s.deliver(ctx, t, s.target(*t), q)
		}
		if err != nil {
			return err
		}
		if reply.ClientRequestID != p.ClientRequestID {
			return harnesskit.ErrClosed
		}
		ack.ClientRequestID = reply.ClientRequestID
		return nil
	})
	if err == nil {
		s.r.event(ctx, "delivery.accepted")
	}
	return ack, err
}

func (s *Threads) deliver(ctx context.Context, t *Thread, target shim.SessionTarget, q shim.SessionRequest) (reply shim.SessionReply, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.delivery", attribute.String("thread_id", t.ID), attribute.String("run_id", t.RunID))
	defer func() { end(err) }()
	return target.Call(ctx, q)
}

func (s *Threads) History(ctx context.Context, id string) ([]harnesskit.Event, error) {
	return s.HistoryForRun(ctx, id, "")
}

// HistoryForRun with a nonempty run never launches or resumes a session.
func (s *Threads) HistoryForRun(ctx context.Context, id, run string) ([]harnesskit.Event, error) {
	page, err := s.readHistory(ctx, id, &threadOperation{history: true, run: run})
	return page.Events, err
}

func (s *Threads) HistoryPage(ctx context.Context, id, run, cursor string) (harnesskit.HistoryPage, error) {
	return s.readHistory(ctx, id, &threadOperation{history: true, paged: true, run: run, cursor: cursor})
}

func (s *Threads) readHistory(ctx context.Context, id string, op *threadOperation) (page harnesskit.HistoryPage, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.history", attribute.String("thread_id", id))
	defer func() { end(err) }()
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	defer context.AfterFunc(s.r.lifetime, cancel)()
	active, err := s.acquire(ctx, id, op)
	if err != nil {
		return harnesskit.HistoryPage{}, err
	}
	if active == op {
		op.err = s.withThread(ctx, id, false, op.read(s))
		s.release(id, op)
	}
	// The socket verifies the run. Release the thread guard before paged I/O
	// so that a slow read never queues input to a running harness.
	page = harnesskit.HistoryPage{Events: slices.Clone(active.events), Next: active.next}
	err = active.err
	if active.target != nil && err == nil {
		page, err = active.target.HistoryPage(ctx, active.native)
	}
	if page.Next != "" {
		page.Next = active.scope + page.Next
	}
	return page, err
}

func (op *threadOperation) read(s *Threads) func(context.Context, *Thread) error {
	return func(ctx context.Context, t *Thread) error {
		if op.run != "" && op.run != t.RunID {
			return harnesskit.ErrBusy
		}
		if op.paged {
			// Bind the resolved session even when the caller omitted run_id.
			data, _ := json.Marshal([]string{t.ID, t.RunID, t.Harness, t.SessionID})
			sum := sha256.Sum256(data)
			op.scope = base64.RawURLEncoding.EncodeToString(sum[:]) + "."
			if op.cursor != "" {
				var ok bool
				op.native, ok = strings.CutPrefix(op.cursor, op.scope)
				if !ok || op.native == "" || len(op.native) > 8192 {
					return harnesskit.ErrInvalid
				}
			}
		}
		if t.Agent != "" {
			history, err := s.r.Iterations.history(ctx, t.IterationID, op)
			op.events = history.Events
			return err
		}
		if !t.CanReadHistory() {
			return harnesskit.ErrUnsupported
		}
		if t.RunID == "" {
			c := harnesskit.Config{Harness: t.Harness, CWD: t.CWD, SessionID: t.SessionID, Env: s.r.opts.Environment}
			title, err := op.offline(ctx, c, s, t.ID)
			if err == nil && title != nil && t.NativeTitle != *title {
				t.NativeTitle = *title
				return s.save(ctx, t)
			}
			return err
		}
		if err := s.ensure(ctx, t, nil); err != nil {
			return err
		}
		target := s.target(*t)
		if op.paged {
			op.target = &target
			return nil
		}
		reply, err := target.Call(ctx, shim.SessionRequest{Method: "history"})
		op.events = reply.Events
		return err
	}
}

func (op *threadOperation) offline(ctx context.Context, c harnesskit.Config, s *Threads, id string) (*string, error) {
	var title *string
	var err error
	if !op.paged {
		op.events, title, err = c.ReadHistoryWithTitle(ctx)
		return title, err
	}
	var page harnesskit.HistoryPage
	caps, err := harnesskit.Catalog(c.Harness, "")
	if err != nil {
		return nil, err
	}
	if caps.ExclusiveHistory {
		key := id + "\x00" + c.Harness + "\x00" + c.SessionID
		var hit bool
		if page, hit = s.cache.Get(key, op.native); !hit {
			var events []harnesskit.Event
			events, title, err = c.ReadHistoryWithTitle(ctx)
			if err != nil {
				return nil, err
			}
			page, err = s.cache.Page(key, events, op.native)
		}
	} else {
		page, title, err = c.ReadHistoryPage(ctx, op.native)
	}
	op.events, op.next = page.Events, page.Next
	if op.cursor != "" {
		title = nil
	}
	return title, err
}

// Watch returns one bounded batch. Continue with the returned run and sequence.
func (s *Threads) Watch(ctx context.Context, id, run string, after uint64) (ThreadBatch, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil {
		return ThreadBatch{}, err
	}
	if (Thread{Metadata: m}).process() {
		return ThreadBatch{}, harnesskit.ErrUnsupported
	}
	gap := run != "" && run != m.RunID
	if gap {
		after = 0
	}
	if m.RunID == "" {
		return ThreadBatch{Gap: gap}, nil
	}
	// Route verification can take longer than the watch failure budget. The
	// startup lock distinguishes this interval from a lost running shim.
	if m.Status == "starting" && m.Agent == "" {
		if _, launching := s.busy.Load(id); launching {
			return ThreadBatch{RunID: m.RunID, Seq: after, Gap: gap}, nil
		}
	}
	r, err := s.processSpec(Thread{Metadata: m}).Target().Call(ctx, shim.SessionRequest{Method: "watch", After: after})
	if m.Agent != "" && after == 0 && s.openingAgent(ctx, m.IterationID, err) {
		return ThreadBatch{RunID: m.RunID, Gap: gap}, nil
	}
	return ThreadBatch{RunID: r.Run, Seq: r.Seq, Gap: gap || r.Gap || err != nil, Events: r.Events}, err
}

func (s *Threads) Respond(ctx context.Context, id, permission, choice string) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.respond", attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.control(ctx, id, shim.SessionRequest{Method: "respond", Permission: permission, Choice: choice})
}
func (s *Threads) Cancel(ctx context.Context, id string) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.cancel", attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.control(ctx, id, shim.SessionRequest{Method: "cancel"})
}

// CancelTurn checks the observed turn under the same guard as Send.
func (s *Threads) CancelTurn(ctx context.Context, id, run, request string) (err error) {
	if run == "" && request == "" {
		return s.Cancel(ctx, id)
	}
	ctx, end := s.r.begin(ctx, "core.thread.cancel", attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		if t.Agent != "" && run != "" && run == t.RunID && request == "" {
			return s.r.Iterations.Cancel(ctx, t.IterationID)
		}
		if t.Agent == "" && t.process() && request == "" && run != "" && run == t.RunID {
			return s.cancelProcess(ctx, t)
		}
		if t.RunID == "" || t.RunID != run || request == "" {
			return harnesskit.ErrBusy
		}
		if err := s.snapshot(ctx, t); err != nil {
			return err
		}
		if t.RequestID != request {
			return harnesskit.ErrBusy
		}
		if t.Agent != "" {
			return s.r.Iterations.Cancel(ctx, t.IterationID)
		}
		_, err := s.target(*t).Call(ctx, shim.SessionRequest{Method: "cancel"})
		return err
	})
}

func (s *Threads) Unload(ctx context.Context, id string) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.unload", attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.control(ctx, id, shim.SessionRequest{Method: "unload"})
}

var errArchived = errors.New("restore the archived thread first")

func (s *Threads) SetArchived(ctx context.Context, id string, archived bool) (err error) {
	name := "core.thread.restore"
	if archived {
		name = "core.thread.archive"
	}
	ctx, end := s.r.begin(ctx, name, attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		if t.Agent != "" {
			// Reservation and removal of agent threads use the runtime lock.
			s.r.mu.Lock()
			defer s.r.mu.Unlock()
			m, err := s.store.Get(ctx, id)
			if err != nil {
				return err
			}
			t.Metadata = m
		}
		if (t.ArchivedAt != "") == archived {
			return nil
		}
		if archived && t.RunID != "" {
			if t.Agent != "" || t.process() {
				return harnesskit.ErrBusy
			}
			if err := s.snapshot(ctx, t); err != nil {
				return err
			}
			if t.Status != "ready" || t.RequestID != "" || len(t.Permissions) > 0 {
				return harnesskit.ErrBusy
			}
		}
		var event Event
		err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
			if err := thread.SetArchived(ctx, tx, id, archived); err != nil {
				return err
			}
			var err error
			event, err = s.r.bus.Append(ctx, tx, "thread.changed", map[string]string{"id": id, "status": t.Status})
			return err
		})
		if err == nil {
			s.r.bus.Notify(event)
		}
		return err
	})
}

func (s *Threads) Remove(ctx context.Context, id string) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.remove", attribute.String("thread_id", id))
	defer func() { end(err) }()
	return s.control(ctx, id, shim.SessionRequest{Method: "remove"})
}
func (s *Threads) control(ctx context.Context, id string, q shim.SessionRequest) error {
	return s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		if t.Agent != "" {
			switch q.Method {
			case "cancel":
				return s.r.Iterations.Cancel(ctx, t.IterationID)
			case "respond":
				return s.r.Iterations.Respond(ctx, t.IterationID, q.Permission, q.Choice)
			default:
				return harnesskit.ErrUnsupported
			}
		}
		if t.process() && t.RunID != "" {
			if q.Method == "cancel" && t.Agent == "" {
				return s.cancelProcess(ctx, t)
			}
			return harnesskit.ErrBusy
		}
		if t.RunID != "" {
			if t.Status == "starting" {
				return harnesskit.ErrBusy
			}
			if _, err := s.target(*t).Call(ctx, q); err != nil {
				return err
			}
			if q.Method != "unload" && q.Method != "remove" {
				return nil
			}
			if err := s.waitStopped(ctx, t); err != nil {
				return err
			}
		}
		switch q.Method {
		case "remove":
			t.Status = "removed"
			if err := s.save(ctx, t); err != nil {
				return err
			}
			s.removeAttachments(ctx)
			return nil
		case "unload":
			return nil
		default:
			return harnesskit.ErrBusy
		}
	})
}
