package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

type Module struct {
	*modkit.Module
	mu      sync.Mutex
	current *process
	active  sync.WaitGroup
}

func New(version string) *Module {
	m := &Module{}
	m.Module = &modkit.Module{
		Name: "scheduler", Version: version,
		Manifest: func() api.Manifest {
			return api.Manifest{
				Exec: "tariboy-module-scheduler", Description: "Agent calendars and scheduled mail",
				Requires:     api.Requires{Core: ">=" + version, Modules: map[string]string{}},
				Permissions:  []string{api.PermSchedulerCallbacks, api.PermAgentsRead},
				LegacyTables: []string{handoverTable},
				AgentData:    []api.AgentData{{Name: "schedules", OnRemove: "delete", Backup: true}, {Name: "rules", OnRemove: "delete", Backup: true}},
			}
		},
		Services: m.services(),
		Hooks: map[string]modkit.HookFunc{
			api.HookAgentExport: admit(m, func(ctx context.Context, s *process, raw json.RawMessage) (any, error) {
				var r api.ExportRequest
				if json.Unmarshal(raw, &r) != nil || !api.ValidAgentName(r.Agent) {
					return nil, ErrInvalid
				}
				return s.export(ctx, r.Agent)
			}),
			api.HookAgentImport: admit(m, func(ctx context.Context, s *process, raw json.RawMessage) (any, error) {
				var r api.ImportRequest
				if json.Unmarshal(raw, &r) != nil {
					return nil, ErrInvalid
				}
				return struct{}{}, s.restore(ctx, r)
			}),
			api.HookDataSnapshot: admit(m, func(ctx context.Context, s *process, raw json.RawMessage) (any, error) {
				dir, err := modkit.SnapshotDir(raw)
				if err != nil {
					return nil, err
				}
				return modkit.SnapshotDB(ctx, s.db, dir, "scheduler.db")
			}),
		},
	}
	return m
}

func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	core, ok := env.Core.(callbacks)
	if !ok {
		return errors.New("missing scheduler callbacks")
	}
	st, err := Open(env.Workdir, nil)
	if err != nil {
		return err
	}
	defer st.Close()
	s := &process{Store: st, core: core, life: ctx}
	if err := modkit.WaitForCore(ctx, func(ctx context.Context) error { return st.ImportLegacy(ctx, core) }); err != nil {
		return err
	}
	if err := s.reconcile(ctx); err != nil {
		return err
	}
	if err := s.cleanup(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	m.current = s
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.current = nil
		m.mu.Unlock()
		m.active.Wait()
	}()
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	sweep := time.NewTicker(30 * time.Second)
	defer sweep.Stop()
	for ctx.Err() == nil {
		if err := s.tick(ctx); err != nil && ctx.Err() == nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticks.C:
		case <-sweep.C:
			if err := s.cleanup(ctx); err != nil {
				slog.Warn("calendar cleanup", "error", err)
			}
		}
	}
	return nil
}

// Capture candidates before reading the registry. Never delete rows of an
// incarnation created while the read was in flight. Keep preserves identity.
func (s *process) cleanup(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT agent,incarnation FROM schedules UNION SELECT agent,incarnation FROM rules")
	if err != nil {
		return err
	}
	var owners []p.Owner
	for rows.Next() {
		var o p.Owner
		if err := rows.Scan(&o.Agent, &o.Incarnation); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, o)
	}
	if err := rows.Err(); err != nil || len(owners) == 0 {
		return err
	}
	views, err := s.core.Agents(ctx)
	if err != nil {
		return err
	}
	live := map[string]string{}
	for _, v := range views {
		if !api.ValidAgentIncarnation(v.Incarnation) || !api.ValidAgentName(v.Name) || live[v.Name] != "" {
			return ErrInvalid
		}
		live[v.Name] = v.Incarnation
	}
	for _, o := range owners {
		if live[o.Agent] == o.Incarnation {
			continue
		}
		g := s.gate(o.Agent)
		if !g.TryLock() {
			continue
		}
		_, err = s.db.ExecContext(ctx, `DELETE FROM schedules WHERE agent=? AND incarnation=?; DELETE FROM rules WHERE agent=? AND incarnation=?`, o.Agent, o.Incarnation, o.Agent, o.Incarnation)
		g.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func admit[I, O any](m *Module, f func(context.Context, *process, I) (O, error)) func(context.Context, I) (O, error) {
	return func(ctx context.Context, raw I) (O, error) {
		m.mu.Lock()
		s := m.current
		if s != nil {
			m.active.Add(1)
		}
		m.mu.Unlock()
		if s == nil {
			var zero O
			return zero, modkit.Error{Status: 503, Code: api.CodeModuleUnavailable, Msg: "Scheduler unavailable"}
		}
		defer m.active.Done()
		if s.life != nil {
			work, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(s.life, cancel)
			defer stop()
			ctx = work
		}
		out, err := f(ctx, s, raw)
		switch {
		case errors.Is(err, ErrInvalid):
			err = modkit.Error{Status: 400, Code: "invalid_schedule", Msg: err.Error()}
		case errors.Is(err, ErrNotFound):
			err = modkit.Error{Status: 404, Code: "not_found", Msg: "schedule not found"}
		case errors.Is(err, errChanged):
			err = modkit.Error{Status: 409, Code: "agent_changed", Msg: err.Error()}
		case errors.Is(err, errBusy):
			err = modkit.Error{Status: 409, Code: "schedule_busy", Msg: err.Error()}
		}
		return out, err
	}
}
