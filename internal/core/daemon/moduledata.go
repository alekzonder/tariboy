package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/maintenance"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// moduleHost is the part of the plugin host the module data hooks use.
type moduleHost interface {
	Modules() []plugins.ModuleInfo
	ModulesWithError() ([]plugins.ModuleInfo, error)
	Hook(module, name string, in, out any, timeout time.Duration) error
	ModulesOff() bool
}

// moduleData connects backup, restore, removal reports and nightly
// maintenance to protocol 2 module hooks and agent_data declarations.
type moduleData struct {
	host moduleHost
}

var (
	_ dispatch.ModuleData           = (*moduleData)(nil)
	_ maintenance.ModuleSnapshotter = (*moduleData)(nil)
)

func newModuleData(host moduleHost) *moduleData { return &moduleData{host: host} }

// modules lists the installed modules by name.
func (d *moduleData) modules() []plugins.ModuleInfo {
	return sortedModules(d.host.Modules())
}

func sortedModules(list []plugins.ModuleInfo) []plugins.ModuleInfo {
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// Export calls agent.export of every module that declares it. A module that
// declares it but cannot answer (disabled, not running, modules off) fails
// the backup: its data exists and nobody can export it.
func (d *moduleData) Export(agent string) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for _, m := range d.modules() {
		if !m.Manifest.HasHook(modproto.HookAgentExport) {
			continue
		}
		if !m.Enabled || !m.Running {
			return nil, d.unavailable(m)
		}
		var resp modproto.ExportResponse
		err := d.host.Hook(m.Name, modproto.HookAgentExport, modproto.ExportRequest{Agent: agent}, &resp, modproto.AgentDataHookTimeout)
		if errors.Is(err, plugins.ErrNotRunning) {
			m.Running = false
			return nil, d.unavailable(m)
		}
		if err != nil {
			return nil, fmt.Errorf("module %s: %s: %w", m.Name, modproto.HookAgentExport, err)
		}
		if slices.Contains(m.Manifest.AgentFields, modproto.AgentFieldCurrentGoalTaskKey) {
			data := bytes.TrimSpace(resp.Data)
			if len(data) == 0 || string(data) == "null" {
				return nil, fmt.Errorf("module %s: %s: missing Goal data", m.Name, modproto.HookAgentExport)
			}
		}
		if len(resp.Data) > 0 && string(resp.Data) != "null" {
			out[m.Name] = resp.Data
		}
	}
	return out, nil
}

// unavailable is the error of a backup that needs a module that cannot
// answer.
func (d *moduleData) unavailable(m plugins.ModuleInfo) error {
	state := "not running"
	switch {
	case !m.Enabled:
		state = "disabled"
	case d.host.ModulesOff():
		state = "not started (the daemon runs with --modules=off)"
	}
	return api.UserError{Code: "module_unavailable", Status: 409, Msg: fmt.Sprintf(
		"module %s keeps data of agents but is %s, so the backup cannot include it; "+
			"start it (tariboy plugin enable %s) or remove it (tariboy plugin rm %s), then back up again",
		m.Name, state, m.Name, m.Name)}
}

// Available reports whether module is installed, enabled, running and
// declares agent.import.
func (d *moduleData) Available(module string) bool {
	for _, m := range d.host.Modules() {
		if m.Name == module {
			return m.Enabled && m.Running && m.Manifest.HasHook(modproto.HookAgentImport)
		}
	}
	return false
}

// Import calls agent.import of module.
func (d *moduleData) Import(module string, req modproto.ImportRequest) error {
	// Preserve the existing hook body for Scripts and all other providers.
	if !slices.ContainsFunc(d.host.Modules(), func(m plugins.ModuleInfo) bool {
		return m.Name == module && (slices.Contains(m.Manifest.AgentFields, modproto.AgentFieldCurrentGoalTaskKey) ||
			m.Name == "groups" && m.Bundled ||
			m.Name == "scheduler" && m.Bundled && m.Manifest.HasPermission(modproto.PermSchedulerCallbacks))
	}) {
		req.Incarnation = ""
	}
	return d.host.Hook(module, modproto.HookAgentImport, req, nil, modproto.AgentDataHookTimeout)
}

// AgentData lists the agent_data of the installed and enabled modules, by
// module name.
func (d *moduleData) AgentData() []store.ModuleData {
	var out []store.ModuleData
	for _, m := range d.modules() {
		if !m.Enabled || len(m.Manifest.AgentData) == 0 {
			continue
		}
		names := make([]string, 0, len(m.Manifest.AgentData))
		for _, data := range m.Manifest.AgentData {
			names = append(names, data.Name)
		}
		out = append(out, store.ModuleData{Module: m.Name, Names: names})
	}
	return out
}

// SnapshotModules lists the enabled modules that declare data.snapshot; one
// that is not running fails its snapshot, which maintenance logs.
func (d *moduleData) SnapshotModules() []string {
	var out []string
	for _, m := range d.modules() {
		if m.Enabled && m.Manifest.HasHook(modproto.HookDataSnapshot) {
			out = append(out, m.Name)
		}
	}
	return out
}

// Snapshot calls data.snapshot of module with dir.
func (d *moduleData) Snapshot(module, dir string) error {
	return d.host.Hook(module, modproto.HookDataSnapshot, modproto.SnapshotRequest{Dir: dir}, nil, modproto.SnapshotHookTimeout)
}

// Nightly calls each provider once. A timeout does not imply a rollback.
func (d *moduleData) Nightly(days int, cutoff time.Time) (map[string]int64, error) {
	const hook = modproto.HookMaintenanceNightly
	req := modproto.MaintenanceNightlyRequest{RetentionDays: days, Cutoff: cutoff}
	deleted := make(map[string]int64)
	modules, err := d.host.ModulesWithError()
	errs := []error{err}
	for _, m := range sortedModules(modules) {
		if !m.Enabled || !m.Manifest.HasHook(hook) {
			continue
		}
		if !m.Running {
			// Only embedded modules (bundled without an executable) should be running with modules off.
			if d.host.ModulesOff() && (!m.Bundled || m.Manifest.Exec != "") {
				continue
			}
			errs = append(errs, fmt.Errorf("module %s: %s: %w", m.Name, hook, plugins.ErrNotRunning))
			continue
		}
		var resp modproto.MaintenanceNightlyResponse
		if err := d.host.Hook(m.Name, hook, req, &resp, modproto.MaintenanceNightlyTimeout); err != nil {
			errs = append(errs, fmt.Errorf("module %s: %s: %w", m.Name, hook, err))
			continue
		}
		if err := mergeNightly(deleted, m, resp); err != nil {
			errs = append(errs, err)
		}
	}
	return deleted, errors.Join(errs...)
}

func mergeNightly(deleted map[string]int64, m plugins.ModuleInfo, resp modproto.MaintenanceNightlyResponse) error {
	if resp.Deleted == nil {
		return fmt.Errorf("module %s: missing nightly deletion counts", m.Name)
	}
	for category, n := range resp.Deleted {
		if category == "" || n < 0 {
			return fmt.Errorf("module %s: invalid nightly deletion count for %q", m.Name, category)
		}
	}
	bundledTasks := m.Bundled && m.Name == "tasks"
	for category, n := range resp.Deleted {
		taskCount := bundledTasks && (category == "tasks" || category == "task_idempotency")
		assessmentCount := m.Bundled && m.Name == "assessments" && category == "assessments"
		if !taskCount && !assessmentCount {
			category = "module:" + m.Name + ":" + category
		}
		deleted[category] = n
	}
	if resp.Error == "" {
		return nil
	}
	if bundledTasks {
		return errors.New(resp.Error)
	}
	return fmt.Errorf("module %s: %s", m.Name, resp.Error)
}
