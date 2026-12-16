// Package compose serves team portability and first-run setup over the module socket.
package compose

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/alekzonder/tariboy/internal/teamportable"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	Name = "compose"
	Exec = "tariboy-module-compose"
)

type Module struct {
	*modkit.Module
	ready   chan struct{}
	mu      sync.Mutex
	current *state
}

type state struct {
	ctx     context.Context
	core    *modkit.Client
	imports teamportable.Service
	setup   *firstRun
	calls   sync.WaitGroup
}

func New(version string) *Module {
	m := &Module{ready: make(chan struct{})}
	m.Module = &modkit.Module{
		Name: Name, Version: version,
		Manifest: func() modproto.Manifest {
			return modproto.Manifest{
				Exec: Exec, Description: "Team imports, exports and first-run setup",
				Permissions: []string{modproto.PermAgentsRead, modproto.PermComposeCallbacks},
				API: modproto.API{
					Groups: []modproto.Group{
						{Path: "team", Summary: "Manage agent teams"},
						{Path: "team.import", Summary: "Import agent teams"},
						{Path: "team.import.archive", Summary: "Import portable team archives"},
						{Path: "onboarding", Summary: "Inspect or retry the first-run setup of the daemon"},
					},
					RawRoutes: teamRoutes(),
				},
			}
		},
		Commands: append(m.teamCommands(), m.onboardingCommands()...),
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /api/groups/{name}/export", m.archive((*state).exportTeam))
			mux.HandleFunc("POST /api/team-imports", m.archive((*state).previewTeam))
		},
	}
	return m
}

func (m *Module) Ready() <-chan struct{} { return m.ready }

// Start runs once under the SDK workdir lock. A setup failure leaves teams available.
func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	core, ok := env.Core.(*modkit.Client)
	if !ok || core == nil || !filepath.IsAbs(env.Workdir) {
		return errors.New("compose requires a core client and an absolute workdir")
	}
	setup, err := newFirstRun(ctx, core)
	if err != nil && ctx.Err() == nil {
		slog.Warn("start first-run setup", "err", err)
	}
	s := &state{ctx: ctx, core: core, setup: setup, imports: teamportable.Service{StagingRoot: filepath.Join(env.Workdir, "team-imports")}}
	m.mu.Lock()
	m.current = s
	close(m.ready)
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	m.current = nil
	m.mu.Unlock()
	s.calls.Wait()
	if setup != nil {
		setup.wait()
	}
	return nil
}

var unavailable = modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "module compose is unavailable"}

func (m *Module) begin(parent context.Context) (*state, context.Context, func()) {
	m.mu.Lock()
	s := m.current
	if s == nil || s.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, nil, nil
	}
	s.calls.Add(1)
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return s, ctx, func() { stop(); cancel(); s.calls.Done() }
}

func (m *Module) archive(run func(*state, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ctx, done := m.begin(r.Context())
		if s == nil {
			modkit.WriteError(w, unavailable)
			return
		}
		defer done()
		run(s, w, r.WithContext(ctx))
	}
}

func (m *Module) command(run func(*state, context.Context, modkit.Params) (any, error)) func(context.Context, modkit.Request) (any, error) {
	return func(ctx context.Context, req modkit.Request) (any, error) {
		s, ctx, done := m.begin(ctx)
		if s == nil {
			return nil, unavailable
		}
		defer done()
		value, err := run(s, ctx, req.Params)
		if err != nil {
			return nil, callbackError(err)
		}
		return value, nil
	}
}

func callbackError(err error) modkit.Error {
	if e, ok := errors.AsType[modkit.Error](err); ok {
		return e
	}
	if e, ok := errors.AsType[*modproto.ServiceError](err); ok {
		return modkit.Error{Status: e.Status, Code: e.Code, Msg: e.Msg, Data: e.Data}
	}
	if e, ok := errors.AsType[*modkit.CoreError](err); ok && e.Code == "module_unavailable" {
		return modkit.Error{Status: e.Status, Code: e.Code, Msg: e.Msg}
	}
	slog.Error("Compose command failed", "err", err)
	return modkit.Error{Status: 500, Code: "internal", Msg: "internal error, see daemon log"}
}
