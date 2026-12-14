// Package assessments serves assessment records and metrics over protocol 2.
package assessments

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/modules/assessments/metrics"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

const (
	Name = "assessments"
	Exec = "tariboy-module-assessments"
)

type coreReads interface {
	assessment.Images
	metrics.Usage
	CallService(context.Context, string, string, any, any) error
}

type state struct {
	db          *sql.DB
	assessments *assessment.Service
	metrics     *metrics.Reader
}

// Module publishes its handlers only while the private database is open.
type Module struct {
	*modkit.Module
	ready   chan struct{}
	mu      sync.RWMutex
	current *state
}

// New declares all handlers without opening the workdir.
func New(version string) *Module {
	m := &Module{ready: make(chan struct{})}
	m.Module = &modkit.Module{
		Name: Name, Version: version,
		Manifest: func() modproto.Manifest {
			return modproto.Manifest{
				Exec: Exec, Description: "Assessments of iterations and tasks, and task and server metrics",
				Permissions:  []string{modproto.PermIterationsImages, modproto.PermAIUsage, modproto.PermModulesCallPrefix + "tasks"},
				Capabilities: []string{Name},
				API: modproto.API{
					Groups: []modproto.Group{
						{Path: "assessment", Summary: "Read assessments of iterations and tasks"},
						{Path: "metrics", Summary: "Task, agent, image, workflow and server metrics"},
					},
					AgentRoutes: agentRoutes(),
				},
			}
		},
		Commands: m.commands(),
		Routes:   m.routes,
		Hooks: map[string]modkit.HookFunc{
			modproto.HookDataSnapshot:       m.snapshot,
			modproto.HookMaintenanceNightly: modkit.MaintenanceNightlyHook(m.nightly),
		},
	}
	return m
}

// Manifest derives the pinned declaration from the same handlers as the process.
func Manifest(version string) modproto.Manifest { return New(version).FullManifest() }

// Ready closes once Start has opened the private store.
func (m *Module) Ready() <-chan struct{} { return m.ready }

// Start runs under the SDK workdir lock. Shutdown takes the write lock to
// drain accepted commands, agent requests and hooks before closing the store.
func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	core, ok := env.Core.(coreReads)
	if !ok {
		return errors.New("assessments require core iteration and service reads")
	}
	db, err := assessment.OpenDB(env.Workdir)
	if err != nil {
		return err
	}
	tasks := taskproto.Services{Call: core.CallService}
	m.mu.Lock()
	m.current = &state{
		db:          db,
		assessments: assessment.New(db, core, tasks, nil),
		metrics:     metrics.New(db, core, tasks, nil),
	}
	close(m.ready)
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	m.current = nil
	m.mu.Unlock()
	return db.Close()
}

var unavailable = modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "module assessments is unavailable"}

func (m *Module) with(run func(*state) (any, error)) (any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return nil, unavailable
	}
	result, err := run(m.current)
	return result, publicError(err)
}

// Preserve the operator and agent envelopes, including typed service details.
func publicError(err error) error {
	var ae *assessment.Error
	var me *metrics.Error
	var se *modproto.ServiceError
	var public modkit.Error
	switch {
	case err == nil, errors.As(err, &public):
		return err
	case errors.As(err, &ae):
		return modkit.Error{Status: ae.Status, Code: ae.Code, Msg: ae.Msg}
	case errors.As(err, &me):
		return modkit.Error{Status: me.Status, Code: me.Code, Msg: me.Msg}
	case errors.As(err, &se):
		return modkit.Error{Status: se.Status, Code: se.Code, Msg: se.Msg, Data: se.Data}
	default:
		slog.Error("assessment request failed", "err", err)
		return modkit.Error{Status: http.StatusInternalServerError, Code: "internal", Msg: "internal error, see daemon log"}
	}
}
