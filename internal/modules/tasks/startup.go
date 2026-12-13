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
	admitted     sync.WaitGroup
	lifetime     context.Context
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
	h, life := p.handler, p.lifetime
	if h != nil {
		p.admitted.Add(1)
	}
	p.mu.Unlock()
	if h == nil {
		modkit.WriteError(w, errUnavailable)
		return
	}
	defer p.admitted.Done()
	// Hijacked event streams outlive SDK HTTP shutdown. Tie them to this
	// serving life so they release their subscriptions before database close.
	if q.URL.Path == streamRoute {
		ctx, cancel := context.WithCancel(q.Context())
		stop := context.AfterFunc(life, cancel)
		defer stop()
		defer cancel()
		q = q.WithContext(ctx)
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
		return p.stopDuringOpen(env.Workdir)
	}
	select {
	case <-ctx.Done():
		return p.stopDuringOpen(env.Workdir)
	case <-p.activated:
	}
	if err := p.cfg.validateRoots(); err != nil {
		return err
	}
	core, ok := env.Core.(*modkit.Client)
	if !ok || core == nil {
		return modkit.ErrCoreNotReady
	}
	db, err := p.openInstallation(ctx, env.Workdir, core)
	if err != nil {
		if ctx.Err() != nil {
			return p.stopDuringOpen(env.Workdir)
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
	if p.register(ctx, r) {
		var workers sync.WaitGroup
		r.StartWorkers(ctx, workers.Go)
		<-ctx.Done()
		p.mu.Lock()
		p.handler = nil
		p.mu.Unlock()
		p.admitted.Wait()
		workers.Wait()
	}
	return nil
}

// A stop can cancel either installation read before the runtime exists.
// Keep the SDK lock and leave enough of StopGrace for worker shutdown.
func (p *Process) stopDuringOpen(workdir string) error {
	select {
	case <-p.activated:
	default:
		return nil
	}
	if p.stopReason() == modproto.StopReasonHandoff {
		return nil
	}
	if err := p.cfg.validateRoots(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	db, err := p.openStoppingInstallation(ctx, workdir)
	if err != nil || db == nil {
		return err
	}
	p.stopRecorders(tasks.NewService(db, p.cfg.CustomerLogin, time.Now))
	return db.Close()
}

// Until the normal worker takes over, only enumerate prior recorders.
// The shutdown pass has its own grace and cannot claim new work.
func (p *Process) stopRecorders(svc *tasks.Service) {
	if p.stopReason() == modproto.StopReasonHandoff {
		return
	}
	w := (&Supervisor{Jobs: svc, Sources: svc, BaseDir: p.cfg.BaseDir, Log: p.cfg.Log}).newWorker()
	w.shutdown(context.Background())
}

// First-attempt completion lets the daemon start the proxy even if a
// replacement failed. Only successful current sets open ordinary traffic.
func (p *Process) register(ctx context.Context, r *Runtime) bool {
	for first := true; ctx.Err() == nil; first = false {
		err := r.publisher.register(ctx, first)
		ready := err == nil && r.service.RegistrationsConfirmed()
		var handler http.Handler
		if ready {
			handler = r.module.Handler()
		}
		p.mu.Lock()
		if ctx.Err() != nil || p.reason != "" {
			p.mu.Unlock()
			return false
		}
		p.attempted = true
		p.handler, p.lifetime = handler, ctx
		p.mu.Unlock()
		if ready {
			return true
		}
		if err != nil {
			r.cfg.Log.Warn("register private Tasks", "err", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(r.publisher.tick):
		}
	}
	return false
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
	if before := cfg.Hooks.BeforeDefaultQueue; before != nil {
		before(ctx)
	}
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		p.stopRecorders(svc)
		return nil, fmt.Errorf("seed default queue: %w", err)
	}
	verify := func(ctx context.Context) error {
		if err := db.checkSnapshotSource(); err != nil {
			return err
		}
		return verifyInstallation(ctx, db.reader, p.installation)
	}
	if err := db.preparePoolReferences(ctx, svc, core, verify); err != nil {
		p.stopRecorders(svc)
		return nil, err
	}
	r := composeRuntime(cfg, svc, db.goals)
	svc.SetMailroom(recoveringMail{&r.mailroom})
	r.OpenModule(ctx)
	r.Bind(ctx, ctx, core)
	r.workflow = r.workflowWorker()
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
