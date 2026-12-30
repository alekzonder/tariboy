package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	catalog "github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type ModuleInfo = module.Info
type ModuleSettings = module.Settings

// ModuleSettings reads public fields, applying a revision-checked patch when changes is non-nil.
func (r *Runtime) ModuleSettings(ctx context.Context, name, revision string, changes map[string]string) (ModuleSettings, error) {
	return r.host.Settings(ctx, name, revision, changes)
}

// Modules exposes operator actions without the private provider channels.
type Modules interface {
	PreviewDigest(context.Context, string) (moduleproto.Manifest, string, error)
	PrepareInstall(context.Context, string, moduleproto.Permissions, string) (func(context.Context) (ModuleInfo, error), error)
	PrepareUninstall(context.Context, string, bool) (func(context.Context) error, error)
	PrepareOperation(context.Context, string, json.RawMessage) (moduleproto.Binding, func(context.Context, int64, func(moduleproto.Progress)) (json.RawMessage, error), error)
	Preview(context.Context, string) (moduleproto.Manifest, error)
	Install(context.Context, string, moduleproto.Permissions) (ModuleInfo, error)
	List(context.Context) ([]ModuleInfo, error)
	Inspect(context.Context, string) (ModuleInfo, error)
	Enable(context.Context, string) error
	Disable(context.Context, string) error
	Restart(context.Context, string) error
	Uninstall(context.Context, string, bool) error
	Logs(context.Context, string) (string, error)
}

func (r *Runtime) openModules() error {
	methods, err := r.moduleMethods(&module.Session{})
	if err != nil {
		return err
	}
	catalog := func() moduleproto.Permissions {
		p := moduleproto.Permissions{Subscriptions: []string{"core.agent.created", "core.agent.updated", "core.agent.removed", "core.agent.started", "core.agent.stopped", "core.iteration.finished"}}
		for _, method := range methods.Methods() {
			p.Methods = append(p.Methods, method.Name)
		}
		return p
	}
	host, err := module.Open(r.store, r.bus, r.opts.BaseDir, r.opts.RuntimeDir, module.Hooks{
		ProcessPolicy: r.opts.ProcessPolicy, Collect: r.opts.Collect, Begin: r.beginModule,
		Catalog: catalog, Registry: r.moduleRegistry, Connected: r.moduleConnected, Purge: r.Mail.purgeModule,
	})
	if err != nil {
		return err
	}
	r.host, r.Modules = host, host
	r.Services = &Services{host: host, runtime: r, snapshot: r.agentSnapshot, grants: func(ctx context.Context, name string) ([]string, error) {
		return agent.LiveGrants(ctx, r.store.DB, name)
	}}
	return nil
}

func (r *Runtime) moduleConnected(p *module.Session) {
	names := p.Manifest.Permissions.Subscriptions
	if len(names) == 0 {
		return
	}
	sub := service.Subscription{Bus: r.bus, Consumer: "module:" + p.Manifest.Name, Names: names, Deliver: func(ctx context.Context, e moduleproto.Event) error { return r.deliverModule(ctx, p.Peer, e) },
		Current: func() bool { return r.Services.host.Ready(p.Manifest.Name) == p },
		Available: func(event string) bool {
			owner, _, _ := strings.Cut(event, ".")
			need := p.Manifest.Dependency(owner)
			if need == "" {
				return true
			}
			if owner == "core" {
				return rpckit.CompatibleAPI(PeerAPIVersion, need)
			}
			provider := r.Services.host.Ready(owner)
			return provider != nil && rpckit.CompatibleAPI(provider.Contract.Version, need)
		}}
	sub.Start(p.Context)
}

// PeerAPIVersion identifies the Core API on the private module channel.
const PeerAPIVersion = module.PeerAPIVersion

// PeerMethods returns only private Core declarations for offline SDK generation.
func PeerMethods() ([]rpckit.Method, error) {
	r := Runtime{Mail: &Mail{}}
	reg, err := r.moduleMethods(&module.Session{})
	if err != nil {
		return nil, err
	}
	return reg.Methods(), nil
}

func (r *Runtime) moduleRegistry(p *module.Session) *rpckit.Registry {
	var reg rpckit.Registry
	local, err := r.moduleMethods(p)
	if err != nil {
		r.opts.Logger.Error("module registry", "err", err)
		return &reg
	}
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		allowed := func(context.Context) bool {
			return r.Services.host.Ready(p.Manifest.Name) == p && slices.Contains(p.Manifest.Permissions.Methods, method)
		}
		return service.Checked(ctx, p.Context, allowed, func(ctx context.Context) (any, error) {
			owner, _, _ := strings.Cut(method, ".")
			need := p.Manifest.Dependency(owner)
			if owner != "core" {
				return r.Services.call(ctx, moduleproto.Caller{Kind: "module", Name: p.Manifest.Name}, method, params, need)
			}
			if version := rpckit.APIVersion(ctx); version != "" && !rpckit.CompatibleAPI(PeerAPIVersion, version) || need != "" && !rpckit.CompatibleAPI(PeerAPIVersion, need) {
				return nil, &rpckit.Error{Code: rpckit.IncompatibleAPI, Message: "incompatible private Core API"}
			}
			var out json.RawMessage
			if err := local.Call(ctx, method, params, &out); err != nil {
				return nil, err
			}
			return out, nil
		})
	})
	return &reg
}

type AgentListParams struct {
	After string `json:"after,omitempty"`
}

type publicAgent struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
}
type agentName struct {
	Name string `json:"name"`
}
type iterationReceipt struct {
	ID string `json:"id"`
}
type moduleAssetParams struct {
	Kind string `json:"kind"`
}
type moduleEvent struct {
	Name string          `json:"name"`
	Data json.RawMessage `json:"data"`
}

func (r *Runtime) moduleMethods(owner *module.Session) (*rpckit.Registry, error) {
	m := owner.Manifest
	var reg rpckit.Registry
	err := errors.Join(
		r.moduleThreads(&reg),
		rpckit.Register(&reg, "core.harness.skills", func(ctx context.Context, p struct {
			Harness string `json:"harness"`
		}) (catalog.SkillDirs, error) {
			home, project := (harnesskit.Config{Env: r.opts.Environment, Harness: p.Harness}).NativeSkillDirs()
			return catalog.SkillDirs{Home: home, Project: project}, nil
		}),
		rpckit.Register(&reg, "core.harness.inventory", func(ctx context.Context, q catalog.InventoryQuery) (catalog.Inventory, error) {
			return catalog.Discover(r.opts.Environment, q)
		}),
		rpckit.Register(&reg, "core.thread.resources", r.moduleThreadResources),
		rpckit.Register(&reg, "core.image.list", func(context.Context, struct{}) ([]Image, error) { return r.Images.List() }),
		rpckit.Register(&reg, "core.image.build", r.moduleBuild(owner)),
		rpckit.Register(&reg, threadPrepare, r.prepareResource(owner, threadPrepare)),
		rpckit.Register(&reg, agentPrepare, r.prepareResource(owner, agentPrepare)),
		rpckit.Register(&reg, "core.module.assets", func(ctx context.Context, in moduleAssetParams) ([]moduleproto.Asset, error) {
			return r.host.Assets(ctx, m.Name, in.Kind, r.opts.Logger)
		}),
		r.Mail.register(&reg, "module:"+m.Name),
		rpckit.Register(&reg, "core.agent.list", func(ctx context.Context, in AgentListParams) ([]publicAgent, error) {
			agents, err := r.Agents.ListPage(ctx, in.After)
			if err != nil {
				return nil, err
			}
			list := make([]publicAgent, len(agents))
			for i, a := range agents {
				list[i] = publicAgent{a.Name, a.Running}
			}
			return list, nil
		}),
		rpckit.Register(&reg, "core.agent.snapshot", r.agentSnapshot),
		rpckit.Register(&reg, "core.agent.get", func(ctx context.Context, in agentName) (publicAgent, error) {
			a, err := r.Agents.Get(ctx, in.Name)
			return publicAgent{a.Name, a.Running}, err
		}),
		rpckit.Register(&reg, "core.iteration.request", func(ctx context.Context, in agentName) (iterationReceipt, error) {
			it, err := r.Iterations.Start(ctx, in.Name)
			return iterationReceipt{it.ID}, err
		}),
		rpckit.Register(&reg, "core.event.publish", func(ctx context.Context, in moduleEvent) (moduleproto.Ack, error) {
			if !slices.Contains(m.Events, in.Name) {
				return moduleproto.Ack{}, service.Denied()
			}
			// Reserve space for the qualified name, IDs and RPC envelope on delivery.
			if len(in.Data) > rpckit.MaxMessageSize-512 {
				return moduleproto.Ack{}, &rpckit.Error{Code: -32602, Message: "event data too large"}
			}
			var e Event
			err := r.store.Update(ctx, func(tx *sql.Tx) error {
				var err error
				e, err = r.bus.Append(ctx, tx, m.Name+"."+in.Name, in.Data)
				return err
			})
			if err == nil {
				r.bus.Notify(e)
			}
			return moduleproto.Ack{ID: strconv.FormatInt(e.ID, 10)}, err
		}),
	)
	return &reg, err
}

// Read the current instance, restricted grants and latest iteration in one SQLite snapshot.
func (r *Runtime) agentSnapshot(ctx context.Context, in agentName) (moduleproto.AgentSnapshot, error) {
	var out moduleproto.AgentSnapshot
	var config, grants, latest []byte
	query := agent.WithGrants(in.Name).Select("agents.name", "agents.instance", "agents.config", "active_grants.grants", latestIteration())
	err := storage.Scan(ctx, r.store.DB, query, &out.Name, &out.Instance, &config, &grants, &latest)
	if errors.Is(err, sql.ErrNoRows) {
		return out, &rpckit.Error{Code: moduleproto.MailboxUnavailable, Message: "unknown agent"}
	}
	if err != nil {
		return out, err
	}
	var a Agent
	if err := json.Unmarshal(config, &a); err != nil {
		return out, err
	}
	out.Running, out.Capabilities = a.Running, a.Capabilities
	if grants != nil {
		if err := json.Unmarshal(grants, &out.Capabilities); err != nil {
			return out, err
		}
	}
	if latest != nil {
		var it Iteration
		if err := json.Unmarshal(latest, &it); err != nil {
			return out, err
		}
		out.LatestID, out.LatestStatus, out.Active = it.ID, it.Status, it.Status == "running"
	}
	return out, nil
}

// ReadInstalledAsset returns a verified local asset tree, even when the daemon
// or provider is stopped. This is for offline operators only.
func ReadInstalledAsset(ctx context.Context, base, name, kind string) (fs.FS, error) {
	asset, err := module.InstalledAsset(ctx, base, name, kind)
	if err != nil {
		return nil, err
	}
	return moduleproto.ReadAssets(asset)
}
