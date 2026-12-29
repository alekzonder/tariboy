// Package core runs agents and their local services independently of the daemon.
package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/events"
	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
)

type Event = events.Event
type EventStream interface {
	Subscribe() (<-chan Event, func())
	Replay(context.Context, string) ([]Event, error)
	Ack(context.Context, string, int64) error
}

type Runtime struct {
	shimPolls  chan shimPoll
	tools      map[string]*http.Server
	Modules    Modules
	host       *module.Host
	Services   *Services
	Agents     *Agents
	Images     *Images
	Mail       *Mail
	Operations *operationkit.Store
	Events     EventStream
	Iterations *Iterations
	Threads    *Threads

	opts  Options
	store *storage.Store
	bus   *events.Bus
	// Serialize lifecycle changes separately from SQLite transactions.
	mu       sync.Mutex
	closed   bool
	lifetime context.Context
	loopDone chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
	wake     chan struct{}
}

func Open(o Options) (*Runtime, error) {
	if err := o.resolve(); err != nil {
		return nil, err
	}
	db, err := storage.Open(o.BaseDir)
	if err != nil {
		return nil, err
	}
	o.resolveEnvironment()
	r := &Runtime{opts: o, store: db, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	if err := r.init(); err != nil {
		db.Close()
		return nil, err
	}
	r.lifetime, r.cancel = context.WithCancel(context.Background())
	context.AfterFunc(r.lifetime, r.stop)
	return r, nil
}

func (r *Runtime) init() error {
	if r.opts.Collect != nil && (r.opts.ProcessPolicy.Tracing || r.opts.ProcessPolicy.Logs) {
		r.shimPolls = make(chan shimPoll, 64)
	}
	r.tools = make(map[string]*http.Server)
	if err := os.MkdirAll(r.opts.RuntimeDir, 0700); err != nil {
		return err
	}
	db := r.store.DB
	bus, err := events.Open(db, r.opts.EventRetention)
	if err != nil {
		return err
	}
	mail, err := mailkit.OpenWithPolicy(db, r.opts.MailPolicy)
	if err != nil {
		return err
	}
	r.Threads = &Threads{r: r, store: thread.New(db)}
	r.Threads.cleanupAttachments(context.Background(), true)
	r.bus = bus
	r.Events = bus
	r.Agents = &Agents{r: r, store: agent.New(db)}
	r.Images = &Images{store: image.Store{Dir: filepath.Join(r.opts.BaseDir, "images")}}
	r.Mail = &Mail{r: r, store: mail}
	r.Iterations = &Iterations{r: r, store: iteration.New(db), reading: make(map[string]bool)}
	if err := r.openModules(); err != nil {
		return err
	}
	r.Operations, err = operationkit.Open(db, filepath.Join(r.opts.BaseDir, "operations"), r.opts.OperationPolicy)
	return err
}

func (r *Runtime) Start(ctx context.Context) (err error) {
	ctx, end := r.begin(ctx, "core.runtime.start")
	defer func() { end(err) }()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loopDone != nil || r.lifetime.Err() != nil {
		return errors.New("runtime cannot be started twice")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	recovery, finish := r.begin(ctx, "core.runtime.recover")
	err = r.Threads.poll(recovery, true)
	finish(err)
	if err != nil {
		r.closeTools()
		return err
	}
	if err := r.host.Start(r.lifetime); err != nil {
		r.closeTools()
		return err
	}
	r.loopDone = make(chan struct{})
	go r.run(r.lifetime)
	r.signal()
	return nil
}

func (r *Runtime) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Cancellation must reach hooks even when a launch holds mu. Wait for
// manual launches and the loop before closing their shared tool servers.
func (r *Runtime) stop() {
	r.mu.Lock()
	loopDone := r.loopDone
	r.mu.Unlock()
	if loopDone != nil {
		<-loopDone
	}
	// Wait for outstanding session operations before the host closes the proxy.
	r.Iterations.readers.Wait()
	r.Threads.life.Lock()
	r.Threads.stopped = true
	r.Threads.life.Unlock()
	r.host.Close()
	r.closeTools()
	close(r.done)
}

// Shutdown detaches running shims. Use Agents.Stop to stop an agent explicitly.
func (r *Runtime) Shutdown(ctx context.Context) error {
	r.cancel()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) Close() error {
	if err := r.Shutdown(context.Background()); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	r.bus.Close()
	return errors.Join(r.Operations.Close(), r.store.Close())
}
