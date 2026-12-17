package groups

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	p "github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

type Module struct {
	*modkit.Module
	active atomic.Pointer[store]
}

type store struct {
	root    *os.Root
	core    modkit.Core
	mu      sync.Mutex
	current *state
}

func New(version string) *Module {
	m := &Module{}
	m.Module = &modkit.Module{
		Name: "groups", Version: version,
		Manifest: func() api.Manifest {
			return api.Manifest{
				Exec: "tariboy-module-groups", Description: "Group membership and shared directories",
				Requires:    api.Requires{Core: ">=" + version, Modules: map[string]string{}},
				Permissions: []string{api.PermAgentsRead},
				AgentData:   []api.AgentData{{Name: "membership", OnRemove: "delete", Backup: true}},
			}
		},
		Services: []modkit.Service{
			service[p.Query](m, p.SnapshotService, "Read groups and members"),
			service[p.Create](m, p.CreateService, "Create or update a group"),
			service[p.Membership](m, p.AssignService, "Assign a member"),
			service[p.Membership](m, p.LeaveService, "Remove a member"),
			service[p.Membership](m, p.SetLeadService, "Make a member the lead"),
			service[p.Rename](m, p.RenameService, "Rename a group"),
			service[p.Remove](m, p.RemoveService, "Remove a group"),
		},
		Hooks: map[string]modkit.HookFunc{
			api.HookAgentExport:  m.export,
			api.HookAgentImport:  m.restore,
			api.HookDataSnapshot: m.snapshot,
		},
	}
	return m
}

func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	if err := m.open(ctx, env); err != nil {
		return err
	}
	<-ctx.Done()
	return m.active.Swap(nil).root.Close()
}

func (m *Module) open(ctx context.Context, env modkit.Env) error {
	if !filepath.IsAbs(env.Workdir) || env.Core == nil {
		return invalid
	}
	if err := os.Mkdir(env.Workdir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	root, err := os.OpenRoot(env.Workdir)
	if err != nil {
		return err
	}
	if err = m.init(ctx, env.Core, root); err != nil {
		root.Close()
	}
	return err
}

func (m *Module) init(ctx context.Context, core modkit.Core, root *os.Root) error {
	if err := checkRoot(root); err != nil {
		return err
	}
	initial, err := load(root)
	if err != nil {
		return err
	}
	s := &store{root: root, core: core, current: initial}
	if err := modkit.WaitForCore(ctx, func(ctx context.Context) error {
		_, err := s.update(ctx, p.SnapshotService, p.Query{})
		return err
	}); err != nil {
		return err
	}
	m.active.Store(s)
	return nil
}

func service[T any](m *Module, name, summary string) modkit.Service {
	return modkit.ServiceOf(name, summary, func(ctx context.Context, r T) (p.Snapshot, error) {
		s := m.active.Load()
		v, err := s.update(ctx, name, r)
		if err != nil {
			return p.Snapshot{}, err
		}
		if err := checkRoot(s.root); err != nil {
			return p.Snapshot{}, err
		}
		return v.snapshot(s.root.Name()), nil
	})
}

var unavailable = modkit.Error{Status: 503, Code: api.CodeModuleUnavailable, Msg: "Groups unavailable"}

func (s *store) identities(ctx context.Context) (map[string]string, error) {
	agents, err := s.core.Agents(ctx)
	if err != nil {
		return nil, err
	}
	if agents == nil {
		return nil, unavailable
	}
	live := map[string]string{}
	seen := map[string]bool{}
	for _, v := range agents {
		if !api.ValidAgentName(v.Name) || !api.ValidAgentIncarnation(v.Incarnation) || live[v.Name] != "" || seen[v.Incarnation] {
			return nil, unavailable
		}
		seen[v.Incarnation] = true
		live[v.Name] = v.Incarnation
	}
	return live, nil
}

// Never reconcile a newer assignment with a registry read that predates it.
func (s *store) update(ctx context.Context, service string, request any) (*state, error) {
	if s == nil {
		return nil, unavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		old := s.current
		s.mu.Unlock()
		live, err := s.identities(ctx)
		s.mu.Lock()
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.current != old {
			continue
		}
		if err := s.checkDirs(); err != nil {
			return nil, err
		}
		if r, ok := request.(p.Remove); ok && r.Volumes {
			retried, err := s.retryCleanup(r.Name)
			if err != nil {
				return nil, err
			}
			if retried {
				request = p.Query{}
			}
		}
		next := old.reconcile(live)
		if err := next.apply(service, request, live); err != nil {
			return nil, err
		}
		if maps.Equal(next.Leads, old.Leads) && maps.Equal(next.Members, old.Members) {
			return old, nil
		}
		if err := s.commit(next, request); err != nil {
			return nil, err
		}
		return next, nil
	}
}

func (s *state) apply(service string, request any, live map[string]string) error {
	switch r := request.(type) {
	case p.Query:
		return nil
	case p.Create:
		return s.create(r, live)
	case p.Membership:
		return s.membership(service, r, live)
	case p.Rename:
		if r.NewName == "" {
			return invalid
		}
		return s.move(r.Name, r.NewName)
	case p.Remove:
		return s.move(r.Name, "")
	case api.ExportRequest:
		if live[r.Agent] == "" {
			return changed
		}
	case api.ImportRequest:
		if r.Incarnation == "" || live[r.Agent] != r.Incarnation {
			return changed
		}
		var a struct {
			Group *string `json:"group"`
		}
		if decode(r.Data, &a) != nil || a.Group == nil || *a.Group != "" && !api.ValidAgentName(*a.Group) {
			return invalid
		}
		s.assign(*a.Group, p.Member{Name: r.Agent, Incarnation: r.Incarnation})
	default:
		return invalid
	}
	return nil
}

func (m *Module) export(ctx context.Context, raw json.RawMessage) (any, error) {
	var r api.ExportRequest
	if json.Unmarshal(raw, &r) != nil {
		return nil, invalid
	}
	v, err := m.active.Load().update(ctx, "", r)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(struct {
		Group string `json:"group"`
	}{v.Members[r.Agent].Group})
	return api.ExportResponse{Data: data}, err
}

func (m *Module) restore(ctx context.Context, raw json.RawMessage) (any, error) {
	var r api.ImportRequest
	if json.Unmarshal(raw, &r) != nil {
		return nil, invalid
	}
	_, err := m.active.Load().update(ctx, "", r)
	return struct{}{}, err
}

func (m *Module) snapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	dir, err := modkit.SnapshotDir(raw)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkRoot(root); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, invalid
	}
	v, err := m.active.Load().update(ctx, p.SnapshotService, p.Query{})
	if err != nil {
		return nil, err
	}
	tmp, err := stage(root, v)
	if err != nil {
		return nil, err
	}
	defer root.Remove(tmp)
	return struct {
		Path string `json:"path"`
	}{filepath.Join(dir, filename)}, root.Rename(tmp, filename)
}
