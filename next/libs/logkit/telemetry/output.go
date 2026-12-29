package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/next/libs/logkit"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type Options struct {
	Service                      string
	Tracing                      bool
	System, ConsoleLevels, Local Levels
	Console                      io.Writer
	Rotation                     logkit.Options
	Remote                       Remote
	// Warn receives a count of lost records. It must not write through this pipeline.
	Warn func(uint64)
	// Allow restricts span and event names, scopes, components, codes and messages
	// to the host catalog. A nil function trusts the host to supply constants.
	Allow func(string) bool
}

type Pipeline struct {
	stop          chan struct{}
	Provider      trace.TracerProvider
	opts          Options
	bridge        slog.Handler
	spans         *sdktrace.TracerProvider
	logs          *sdklog.LoggerProvider
	mu            sync.RWMutex
	closed        bool
	local, remote chan Record
	workers       sync.WaitGroup
	lost          atomic.Uint64
	cancel        context.CancelFunc
	closeFiles    func() error
}

func (o Options) allowed(s string) bool { return o.Allow == nil || o.Allow(s) }

func Open(dir string, opts Options) (*Pipeline, error) {
	if opts.Service != "" && !safeName(opts.Service) {
		return nil, errors.New("invalid telemetry service")
	}
	if err := opts.Remote.Validate(); err != nil {
		return nil, err
	}
	p := &Pipeline{opts: opts}
	if opts.Tracing {
		if err := p.openFiles(dir); err != nil {
			return nil, err
		}
	}
	if (opts.Tracing && opts.Remote.Traces) || opts.Remote.Logs {
		ctx, cancel := context.WithCancel(context.Background())
		p.cancel = cancel
		p.remote = make(chan Record, 1024)
		p.workers.Go(func() { p.send(ctx) })
	}
	p.providers()
	if opts.Warn != nil && (p.local != nil || p.remote != nil) {
		p.stop = make(chan struct{})
		p.workers.Go(func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					p.warn()
				case <-p.stop:
					return
				}
			}
		})
	}
	return p, nil
}

func (p *Pipeline) openFiles(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return errors.New("unsafe telemetry directory")
	}
	spans, err := logkit.Open(filepath.Join(dir, "spans.jsonl"), p.opts.Rotation)
	if err != nil {
		return err
	}
	logs, err := logkit.Open(filepath.Join(dir, "logs.jsonl"), p.opts.Rotation)
	if err != nil {
		return errors.Join(err, spans.Close())
	}
	p.closeFiles = func() error { return errors.Join(logs.Close(), spans.Close()) }
	p.local = make(chan Record, 1024)
	p.workers.Go(func() {
		for r := range p.local {
			file := logs
			if r.Kind == "span" {
				file = spans
			}
			if file.WriteJSON(r) != nil {
				p.lost.Add(1)
			}
		}
	})
	return nil
}

func (p *Pipeline) submit(r Record) {
	r.Version = 1
	if r.Service == "" {
		r.Service = p.opts.Service
	}
	var level slog.Level
	span := r.Kind == "span"
	if !span && level.UnmarshalText([]byte(r.Level)) != nil {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return
	}
	if p.local != nil && (span || p.opts.Local.enabled(r.Component, level)) {
		p.enqueue(p.local, r)
	}
	remote := p.opts.Remote
	if p.remote != nil && (span && remote.Traces || !span && remote.Logs && remote.Levels.enabled(r.Component, level)) {
		p.enqueue(p.remote, r)
	}
}

func (p *Pipeline) enqueue(q chan Record, r Record) {
	select {
	case q <- r:
	default:
		p.lost.Add(1)
	}
}

func (p *Pipeline) send(ctx context.Context) {
	batch := make([]Record, 0, 64)
	flush := func() {
		if len(batch) > 0 {
			if p.opts.Remote.send(ctx, batch) != nil {
				p.lost.Add(uint64(len(batch)))
			}
			clear(batch)
			batch = batch[:0]
		}
	}
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case r, ok := <-p.remote:
			if !ok {
				flush()
				return
			}
			batch = append(batch, r)
			if len(batch) == cap(batch) {
				flush()
			}
		case <-timer.C:
			flush()
		}
	}
}

func (p *Pipeline) warn() {
	if n := p.lost.Swap(0); n != 0 && p.opts.Warn != nil {
		p.opts.Warn(n)
	}
}

func (p *Pipeline) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	if p.spans != nil {
		err = p.spans.Shutdown(ctx)
	}
	if p.logs != nil {
		err = errors.Join(err, p.logs.Shutdown(ctx))
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return err
	}
	p.closed = true
	if p.stop != nil {
		close(p.stop)
	}
	if p.local != nil {
		close(p.local)
	}
	if p.remote != nil {
		close(p.remote)
	}
	p.mu.Unlock()
	if p.cancel != nil {
		defer p.cancel()
		defer context.AfterFunc(ctx, p.cancel)()
	}
	p.workers.Wait()
	p.warn()
	if p.closeFiles != nil {
		err = errors.Join(err, p.closeFiles())
	}
	return err
}
