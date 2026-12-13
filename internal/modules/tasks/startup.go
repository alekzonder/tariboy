package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

// Process is the private startup fixture. Only the outer SDK module is
// served during the handshake. The inner module owns all ordinary traffic.
type Process struct {
	Module       *modkit.Module
	cfg          RuntimeConfig
	installation string
	activated    chan struct{}
	mu           sync.Mutex
	cancel       context.CancelFunc
	reason       string
	attempted    bool
	handler      http.Handler
}

func NewProcess(cfg RuntimeConfig, installation string) *Process {
	p := &Process{cfg: cfg, installation: installation, activated: make(chan struct{})}
	p.Module = &modkit.Module{
		Name: Name, Version: cfg.Version,
		Services: []modkit.Service{p.startupService()},
		Hooks:    map[string]modkit.HookFunc{modproto.HookModuleStop: p.stop},
		Routes:   func(mux *http.ServeMux) { mux.HandleFunc("/", p.serve) },
	}
	return p
}

func (p *Process) serve(w http.ResponseWriter, q *http.Request) {
	p.mu.Lock()
	h := p.handler
	p.mu.Unlock()
	if h == nil {
		modkit.WriteError(w, errUnavailable)
		return
	}
	h.ServeHTTP(w, q)
}

func (p *Process) status(_ context.Context, _ taskproto.StartupStatusRequest) (taskproto.StartupStatusResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reason != "" {
		return taskproto.StartupStatusResponse{}, errUnavailable
	}
	select {
	case <-p.activated:
	default:
		close(p.activated)
	}
	return taskproto.StartupStatusResponse{Attempted: p.attempted, Ready: p.handler != nil}, nil
}

func (p *Process) stop(_ context.Context, data json.RawMessage) (any, error) {
	var req modproto.StopRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reason == "" {
		p.reason = req.Reason
		if p.reason == "" {
			p.reason = modproto.StopReasonStop
		}
		p.handler = nil
		if p.cancel != nil {
			p.cancel()
		}
	}
	return struct{}{}, nil
}

func (p *Process) stopReason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A failed startup or signal without a hook leaves recorder ownership
	// with the next supervised life.
	if p.reason == "" {
		return modproto.StopReasonHandoff
	}
	return p.reason
}

// Start is the SDK start callback. A refused activation never receives a
// poll, so it cannot change private data or core registrations.
func (p *Process) Start(parent context.Context, env modkit.Env) (result error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	p.mu.Lock()
	p.cancel = cancel
	stopped := p.reason != ""
	p.mu.Unlock()
	if stopped {
		return nil
	}
	select {
	case <-ctx.Done():
		return nil
	case <-p.activated:
	}
	if err := p.cfg.validateRoots(); err != nil {
		return err
	}
	core, ok := env.Core.(*modkit.Client)
	if !ok || core == nil {
		return modkit.ErrCoreNotReady
	}
	db, err := openInstallation(ctx, env.Workdir, p.installation, core)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("open private Tasks: %w", err)
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	r, err := p.recoverRuntime(ctx, db, core)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("recover private Tasks: %w", err)
	}
	defer r.stopRecovery()
	// Registration must confirm both complete sets before admission.
	<-ctx.Done()
	return nil
}

// Ensure all eager closes stay in the local outbox, including effects
// produced by a recovered workflow after Goal catch-up.
type recoveringMail struct{ tasks.Mailroom }

func (recoveringMail) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}

func (p *Process) recoverRuntime(ctx context.Context, db *database, client *modkit.Client) (*Runtime, error) {
	core, err := modkit.NewStrictGoalReader(client)
	if err != nil {
		return nil, err
	}
	cfg := p.cfg
	cfg.DB, cfg.Read, cfg.StopReason = db.writer, db.reader, p.stopReason
	svc := tasks.NewService(db.writer, cfg.CustomerLogin, time.Now)
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		return nil, fmt.Errorf("seed default queue: %w", err)
	}
	verify := func(ctx context.Context) error {
		if err := db.checkSnapshotSource(); err != nil {
			return err
		}
		return verifyInstallation(ctx, db.reader, p.installation)
	}
	if err := db.preparePoolReferences(ctx, svc, core, verify); err != nil {
		return nil, err
	}
	r := composeRuntime(cfg, svc, db.goals)
	svc.SetMailroom(recoveringMail{&r.mailroom})
	r.OpenModule(ctx)
	r.Bind(ctx, ctx, core)
	r.iterationEvents.setLifetime(ctx)
	if err := p.recoverWork(ctx, r, db, core); err != nil {
		r.stopRecovery()
		return nil, err
	}
	svc.SetMailroom(&r.mailroom)
	return r, nil
}

func (p *Process) recoverWork(ctx context.Context, r *Runtime, db *database, core *modkit.Client) error {
	hooks, err := r.privateGoalHooks()
	if err != nil {
		return err
	}
	p.configureModule(r.module, db, hooks)
	if !reflect.DeepEqual(r.module.FullManifest(), ProcessManifest(r.cfg.Version)) {
		return errors.New("private Tasks manifest changed after discovery")
	}
	if err := r.drainIterationEvents(ctx); err != nil {
		return fmt.Errorf("recover iteration events: %w", err)
	}
	if err := drainBudgetEvents(ctx, core, r.budgetHandler(), r.cfg.Log); err != nil {
		return fmt.Errorf("recover budget events: %w", err)
	}
	r.workflow = r.workflowWorker()
	if !r.workflow.observeRunning(ctx) {
		return errors.New("cannot account for running workflows")
	}
	r.workflow.wg.Wait()
	return ctx.Err()
}

func (r *Runtime) stopRecovery() {
	r.module.StopWorkflowImages()
	r.iterationEvents.joinDrains()
	if r.workflow != nil {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.workflow.shutdown(r.cfg.workflowContext(ctx))
	}
}

func (db *database) snapshotHook(ctx context.Context, body json.RawMessage) (any, error) {
	var req modproto.SnapshotRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	path, err := db.snapshot(ctx, req.Dir)
	return struct {
		Path string `json:"path"`
	}{path}, err
}
