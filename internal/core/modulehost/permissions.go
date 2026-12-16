package modulehost

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/mailproto"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// CoreMailSenders are the system:<component> senders the core's own code
// sends mail as. No module may declare one of them in mail.senders.
// TestCoreMailSendersCoverTheCoreCode scans the core code for system:<name>
// literals and fails on one this list lacks. The senders of Tasks
// (system:budget, system:goal, system:tasks, system:workflow) are the core
// module tasks's own: it declares them and sends through the module API.
var CoreMailSenders = []string{
	"system:proxy",
	"system:schedule",
	"system:tariboyd",
}

// CoreMailKinds are the letter kinds the core's own code sends. No module may
// declare one of them in mail.kinds.
var CoreMailKinds = mailproto.CoreMailKinds

// CanUsePrivate checks both the host-issued identity and the declared grant.
func (id Identity) CanUsePrivate(permission string) bool {
	owner := bundled.PrivateOwner(permission)
	return owner != "" && owner == id.Name && id.TrustedModule() && slices.Contains(id.Permissions, permission)
}

func (id Identity) CanAuditRedelivery() bool {
	return id.CanUsePrivate(modproto.PermAuditRedelivery)
}

// TrustedModule requires host-issued provenance. A disk-backed module can
// also be bundled and declare the same permissions on restart.
func (id Identity) TrustedModule() bool {
	return id.trusted && id.Bundled && id.Protocol == modproto.ProtocolV2
}

// CanReferenceAgents checks the approved identity and grant at dispatch.
func (id Identity) CanReferenceAgents() bool {
	return id.TrustedModule() && slices.Contains(id.Permissions, modproto.PermAgentsReferences)
}

// CheckPermissions rejects the manifest fields only a module shipped with the
// core may use: the agents.runtime, runtime.environment, agents.fields, mail.send_as, mail.read,
// ai.limits, ai.usage, iteration.focus, stores.workflows.read and operations.write
// permissions, agent_fields, the iteration.prepare, mail.tidy and agent.remove.check
// hooks, the events iteration.finished (it carries the focus key of an
// iteration), agent.config_changed and customer.renamed, mail.senders,
// mail.legacy_key_prefixes, legacy_tables and agent_bins.
// Any manifest, bundled or not, is refused when it declares a
// sender of the core (CoreMailSenders) or the event ai.limit.exhausted without
// the permission ai.limits, so only a bundled module may declare that event.
// The error is an api.UserError permission_denied with status 403 that names
// the field or the sender.
// Ordinary disk installs are never eligible for audit.redelivery, agents.references,
// iterations.images, images.latest, images.portable, stores.callbacks, compose.callbacks,
// telegram.callbacks or modules.call:<module>.
func CheckPermissions(m Manifest, bundled bool) error {
	return checkPermissions(m, bundled, false)
}

func requiresTrustedModule(permission string) bool {
	return permission == modproto.PermAgentsReferences || permission == modproto.PermIterationsImages ||
		permission == modproto.PermImagesLatest || strings.HasPrefix(permission, modproto.PermModulesCallPrefix)
}

func checkTrustedPermissions(m Manifest, shipped, trusted bool) error {
	verified := shipped && trusted && m.IsModule()
	if bundled.ReservedName(m.Name) && !verified {
		return permissionDenied(m.Name, "reserved "+m.Name+" name")
	}
	if !verified || m.Name != bundled.PrivateOwner(modproto.PermStoresCallbacks) {
		if err := checkImageCreator(m); err != nil {
			return err
		}
	}
	for _, p := range m.Permissions {
		if owner := bundled.PrivateOwner(p); owner != "" && (!verified || m.Name != owner) {
			return denyPrivate(m.Name, p, owner)
		}
		if !(shipped && trusted) && requiresTrustedModule(p) {
			return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
				Msg: fmt.Sprintf("module %s may not use permission %s: reserved for trusted modules", m.Name, p)}
		}
	}
	return nil
}

func denyPrivate(name, permission, owner string) error {
	switch permission {
	case modproto.PermSchedulerCallbacks:
		return permissionDenied(name, permission)
	case modproto.PermImagesPortable, modproto.PermStoresCallbacks, modproto.PermAuditRedelivery:
		return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
			Msg: fmt.Sprintf("module %s may not use permission %s: reserved for trusted %s", name, permission, strings.ToUpper(owner[:1])+owner[1:])}
	}
	return permissionDenied(name, "permission "+permission)
}

// Keep the former core capability and build route reserved even when
// the operator disables or removes Stores.
func checkImageCreator(m Manifest) error {
	if slices.Contains(m.Capabilities, "image-creator") {
		return permissionDenied(m.Name, "capability image-creator")
	}
	for _, route := range m.API.AgentRoutes {
		if route.Method == http.MethodPost && matchesImageBuild(route.Path) {
			return permissionDenied(m.Name, "POST /tools/image/build")
		}
	}
	return nil
}

// Use the gateway's routing semantics for wildcards as well as literal paths.
func matchesImageBuild(path string) bool {
	mux := http.NewServeMux()
	// Invalid patterns are rejected by the gateway. ServeMux panics on registration.
	defer func() { _ = recover() }()
	mux.Handle(path, http.NotFoundHandler())
	_, pattern := mux.Handler(&http.Request{Method: http.MethodPost, URL: &url.URL{Path: "/tools/image/build"}})
	return pattern != ""
}

func checkPermissions(m Manifest, bundled, trusted bool) error {
	if err := checkTrustedPermissions(m, bundled, trusted); err != nil {
		return err
	}
	for _, sender := range m.Mail.Senders {
		if slices.Contains(CoreMailSenders, sender) {
			return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
				Msg: fmt.Sprintf("module %s may not use mail sender %s: the core sends as it", m.Name, sender)}
		}
	}
	if slices.Contains(m.Events, modproto.EventAILimitExhausted) && !m.HasPermission(modproto.PermAILimits) {
		return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
			Msg: fmt.Sprintf("module %s may not use event %s without permission %s", m.Name, modproto.EventAILimitExhausted, modproto.PermAILimits)}
	}
	if bundled {
		return nil
	}
	for _, permission := range []string{
		modproto.PermAgentsRuntime, modproto.PermAgentsFields, modproto.PermMailSendAs, modproto.PermMailRead,
		modproto.PermAILimits, modproto.PermAIUsage, modproto.PermIterationFocus,
		modproto.PermStoresWorkflowsRead, modproto.PermOperationsWrite, modproto.PermRuntimeEnvironment,
	} {
		if m.HasPermission(permission) {
			return permissionDenied(m.Name, "permission "+permission)
		}
	}
	switch {
	case len(m.AgentFields) > 0:
		return permissionDenied(m.Name, "agent_fields")
	case m.HasHook(modproto.HookIterationPrepare):
		return permissionDenied(m.Name, "hook "+modproto.HookIterationPrepare)
	case m.HasHook(modproto.HookMailTidy):
		return permissionDenied(m.Name, "hook "+modproto.HookMailTidy)
	case m.HasHook(modproto.HookAgentRemoveCheck):
		return permissionDenied(m.Name, "hook "+modproto.HookAgentRemoveCheck)
	case slices.Contains(m.Events, modproto.EventIterationFinished):
		return permissionDenied(m.Name, "event "+modproto.EventIterationFinished)
	case slices.Contains(m.Events, modproto.EventAgentConfigChanged):
		return permissionDenied(m.Name, "event "+modproto.EventAgentConfigChanged)
	case slices.Contains(m.Events, modproto.EventCustomerRenamed):
		return permissionDenied(m.Name, "event "+modproto.EventCustomerRenamed)
	case len(m.Mail.Senders) > 0:
		return permissionDenied(m.Name, "mail.senders")
	case len(m.Mail.LegacyKeyPrefixes) > 0:
		return permissionDenied(m.Name, "mail.legacy_key_prefixes")
	case len(m.LegacyTables) > 0:
		return permissionDenied(m.Name, "legacy_tables")
	case len(m.AgentBins) > 0:
		return permissionDenied(m.Name, "agent_bins")
	}
	return nil
}

func permissionDenied(module, field string) error {
	return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
		Msg: fmt.Sprintf("module %s may not use %s: only modules shipped with tariboy may", module, field)}
}

// Approved checks host-issued grants independently of the manifest permissions.
func (id Identity) Approved(permission string) bool { return slices.Contains(id.approved, permission) }

func requestedGrants(m Manifest) []string {
	var grants []string
	for _, p := range m.Permissions {
		if p == modproto.PermUIDisplay || strings.HasPrefix(p, modproto.PermServicesCallPrefix) || modulemanifest.EventPermission(p) {
			grants = append(grants, p)
		}
	}
	return grants
}

func needsApproval(m Manifest) bool {
	return len(requestedGrants(m)) > 0 || slices.ContainsFunc(m.API.ServiceRoutes, func(r modproto.ServiceRoute) bool { return r.Public })
}

func checkGrants(m Manifest, grants []string) error {
	want := requestedGrants(m)
	slices.Sort(want)
	got := slices.Clone(grants)
	slices.Sort(got)
	if !slices.Equal(want, got) || len(slices.Compact(want)) != len(got) {
		return approvalError(m.Name)
	}
	return nil
}

func approvalError(name string) error {
	return api.UserError{Code: "permission_denied", Status: http.StatusForbidden, Msg: fmt.Sprintf("module %s requires exact operator grants for this manifest", name)}
}

func loadForApproval(dir string) (Manifest, string, error) {
	raw, err := manifestBytes(dir)
	if err != nil {
		return Manifest{}, "", err
	}
	m, err := validatedManifest(raw)
	return m, fmt.Sprintf("%x", sha256.Sum256(raw)), err
}

func (h *Host) currentUIApproval(expected Record) bool {
	rec, ok, err := h.cfg.Store.Get(expected.Name)
	return err == nil && ok && rec.Enabled && rec.Version == expected.Version &&
		rec.manifestHash == expected.manifestHash && rec.grants == expected.grants
}

func verifyApproval(rec Record, dir string) error {
	raw, err := manifestBytes(dir)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != rec.manifestHash {
		return approvalError(rec.Name)
	}
	return nil
}

// Bind the grant to this process even when its routes remain announced
// between a crash and the next successful handshake.
func (h *Host) uiRegistration(rec Record, exit <-chan struct{}) func() bool {
	id := h.servingIdentity(rec.Name)
	if !id.Approved(modproto.PermUIDisplay) {
		return nil
	}
	life := id.Lifetime()
	return func() bool {
		if !h.currentUIApproval(rec) || h.servingLifetime(rec.Name) != life {
			return false
		}
		select {
		case <-exit:
			return false
		default:
			return true
		}
	}
}
