package plugins

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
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
var CoreMailKinds = []string{"budget.warn", "schedule.fire"}

// CoreAddressSchemes are the recipient schemes the core resolves itself
// (mail.CoreAddressSchemes, the one list). No module may declare one of them
// in mail.address_schemes.
var CoreAddressSchemes = mail.CoreAddressSchemes

// CheckPermissions rejects the manifest fields only a module shipped with the
// core may use: the agents.runtime, agents.fields, mail.send_as, mail.read,
// ai.limits, ai.usage, iteration.focus and operations.write permissions,
// agent_fields, the iteration.prepare, mail.tidy and agent.remove.check
// hooks, the events iteration.finished (it carries the focus key of an
// iteration), agent.config_changed and customer.renamed, mail.senders,
// mail.legacy_key_prefixes, legacy_tables and agent_bins.
// Any manifest, bundled or not, is refused when it declares a
// sender of the core (CoreMailSenders) or the event ai.limit.exhausted without
// the permission ai.limits, so only a bundled module may declare that event.
// The error is an api.UserError permission_denied with status 403 that names
// the field or the sender.
func CheckPermissions(m Manifest, bundled bool) error {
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
	switch {
	case m.HasPermission(modproto.PermAgentsRuntime):
		return permissionDenied(m.Name, "permission "+modproto.PermAgentsRuntime)
	case m.HasPermission(modproto.PermAgentsFields):
		return permissionDenied(m.Name, "permission "+modproto.PermAgentsFields)
	case m.HasPermission(modproto.PermMailSendAs):
		return permissionDenied(m.Name, "permission "+modproto.PermMailSendAs)
	case m.HasPermission(modproto.PermMailRead):
		return permissionDenied(m.Name, "permission "+modproto.PermMailRead)
	case m.HasPermission(modproto.PermAILimits):
		return permissionDenied(m.Name, "permission "+modproto.PermAILimits)
	case m.HasPermission(modproto.PermAIUsage):
		return permissionDenied(m.Name, "permission "+modproto.PermAIUsage)
	case m.HasPermission(modproto.PermIterationFocus):
		return permissionDenied(m.Name, "permission "+modproto.PermIterationFocus)
	case m.HasPermission(modproto.PermStoresWorkflowsRead):
		return permissionDenied(m.Name, "permission "+modproto.PermStoresWorkflowsRead)
	case m.HasPermission(modproto.PermOperationsWrite):
		return permissionDenied(m.Name, "permission "+modproto.PermOperationsWrite)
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
