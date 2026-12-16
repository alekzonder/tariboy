package modulehost

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestCheckPermissionsRejectsPrivilegedFieldsOfExternalModules(t *testing.T) {
	t.Parallel()
	operations := specModule(t)
	operations.Mail.Senders, operations.LegacyTables, operations.AgentBins = nil, nil, nil
	operations.Permissions = []string{modproto.PermOperationsWrite}
	if err := operations.Validate(); err != nil {
		t.Fatalf("manifest with operations.write invalid: %v", err)
	}
	reader := operations
	reader.Permissions = []string{modproto.PermStoresWorkflowsRead}
	if err := reader.Validate(); err != nil {
		t.Fatalf("manifest with stores.workflows.read invalid: %v", err)
	}
	tests := []struct {
		name  string
		m     Manifest
		field string
	}{
		{"agents.runtime", Manifest{Name: "x", Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRuntime}}, "agents.runtime"},
		{"agents.fields", Manifest{Name: "x", Permissions: []string{modproto.PermAgentsFields}}, "agents.fields"},
		{"operations.write", operations, "permission operations.write"},
		{"stores.workflows.read", reader, "permission stores.workflows.read"},
		{"agent_fields", Manifest{Name: "x", AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey}}, "agent_fields"},
		{"legacy key prefixes", Manifest{Name: "x", Mail: MailCaps{LegacyKeyPrefixes: []string{"script-run:"}}}, "mail.legacy_key_prefixes"},
		{"legacy tables", Manifest{Name: "x", LegacyTables: []string{"scripts"}}, "legacy_tables"},
		{"agent.remove.check hook", Manifest{Name: "x", Hooks: []string{modproto.HookAgentRemoveCheck}}, "hook " + modproto.HookAgentRemoveCheck},
	}
	for _, tc := range tests {
		err := CheckPermissions(tc.m, false)
		var ue api.UserError
		if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden {
			t.Errorf("%s: error = %#v, want UserError permission_denied 403", tc.name, err)
			continue
		}
		if !strings.Contains(ue.Msg, tc.field) {
			t.Errorf("%s: message %q does not name %s", tc.name, ue.Msg, tc.field)
		}
		if err := CheckPermissions(tc.m, true); err != nil {
			t.Errorf("%s: bundled manifest rejected: %v", tc.name, err)
		}
	}
	plain := Manifest{Name: "x", Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRead},
		Hooks: []string{modproto.HookMaintenanceNightly}}
	if err := CheckPermissions(plain, false); err != nil {
		t.Errorf("ordinary external manifest rejected: %v", err)
	}
}

// iteration.finished carries the focus key, so only a shipped module hears it;
// agent.changed carries only a reason and is open to any module.
func TestCheckPermissionsIterationEventsOfShippedModulesOnly(t *testing.T) {
	t.Parallel()
	module := func(event string) Manifest {
		m := specModule(t)
		// The spec module declares fields of shipped modules; only its events matter here.
		m.Mail.Senders, m.Mail.LegacyKeyPrefixes, m.LegacyTables, m.AgentBins = nil, nil, nil, nil
		m.Permissions = []string{modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermEventsRead}
		m.Events = []string{event}
		if err := m.Validate(); err != nil {
			t.Fatalf("manifest with %s invalid: %v", event, err)
		}
		return m
	}
	finished := module(modproto.EventIterationFinished)
	err := CheckPermissions(finished, false)
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden ||
		!strings.Contains(ue.Msg, "event "+modproto.EventIterationFinished) {
		t.Fatalf("external iteration.finished: error = %#v, want permission_denied 403 naming the event", err)
	}
	if err := CheckPermissions(finished, true); err != nil {
		t.Fatalf("bundled iteration.finished rejected: %v", err)
	}
	if err := CheckPermissions(module(modproto.EventAgentChanged), false); err != nil {
		t.Fatalf("external agent.changed rejected: %v", err)
	}
}

func TestCheckPermissionsMailPermissionsOfCoreModulesOnly(t *testing.T) {
	t.Parallel()
	for _, perm := range []string{modproto.PermMailSendAs, modproto.PermMailRead} {
		m := Manifest{Name: "x", Permissions: []string{modproto.PermMailSend, perm}}
		err := CheckPermissions(m, false)
		var ue api.UserError
		if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden {
			t.Errorf("%s: error = %#v, want UserError permission_denied 403", perm, err)
			continue
		}
		if !strings.Contains(ue.Msg, perm) {
			t.Errorf("%s: message %q does not name the permission", perm, ue.Msg)
		}
		if err := CheckPermissions(m, true); err != nil {
			t.Errorf("%s: bundled manifest rejected: %v", perm, err)
		}
	}
	external := Manifest{Name: "x",
		Permissions: []string{modproto.PermMailSend, modproto.PermMailClose, modproto.PermMailAddresses},
		Mail:        MailCaps{Kinds: []modproto.MailKind{{Kind: "ticket.opened"}}, AddressSchemes: []string{"tickets"}}}
	if err := CheckPermissions(external, false); err != nil {
		t.Errorf("mail.close, mail.addresses, mail.kinds and mail.address_schemes of an external module rejected: %v", err)
	}
}

// customer.renamed carries the full user principals of a login adoption, so
// only a shipped module may declare it.
func TestCheckPermissionsCustomerRenamedOfShippedModulesOnly(t *testing.T) {
	t.Parallel()
	module := func(event string) Manifest {
		m := specModule(t)
		m.Mail.Senders, m.Mail.LegacyKeyPrefixes, m.LegacyTables, m.AgentBins = nil, nil, nil, nil
		m.Permissions = []string{modproto.PermMailSend, modproto.PermEventsRead}
		m.Events = []string{event}
		if err := m.Validate(); err != nil {
			t.Fatalf("manifest with %s invalid: %v", event, err)
		}
		return m
	}
	renamed := module(modproto.EventCustomerRenamed)
	err := CheckPermissions(renamed, false)
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden ||
		!strings.Contains(ue.Msg, "event "+modproto.EventCustomerRenamed) {
		t.Fatalf("external customer.renamed: error = %#v, want permission_denied 403 naming the event", err)
	}
	if err := CheckPermissions(renamed, true); err != nil {
		t.Fatalf("bundled customer.renamed rejected: %v", err)
	}
}

// iteration.focus relabels an iteration's AI spending: a manifest may declare
// it, but only a shipped module may hold it.
func TestCheckPermissionsIterationFocusOfShippedModulesOnly(t *testing.T) {
	t.Parallel()
	m := mailKindsModule()
	// Only the permission matters here: drop the fields of shipped modules.
	m.Mail.Senders = nil
	m.Permissions = []string{modproto.PermMailSend, modproto.PermMailClose, modproto.PermIterationFocus}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest with iteration.focus invalid: %v", err)
	}
	err := CheckPermissions(m, false)
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden ||
		!strings.Contains(ue.Msg, "permission "+modproto.PermIterationFocus) {
		t.Fatalf("external iteration.focus: error = %#v, want permission_denied 403 naming the permission", err)
	}
	if err := CheckPermissions(m, true); err != nil {
		t.Fatalf("bundled iteration.focus rejected: %v", err)
	}
}

func TestRedeliveryProviderAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                     string
		protocol                 int
		shipped, verified, allow bool
	}{
		{"tasks", 2, true, true, true},
		{"tasks", 1, true, true, false},
		{"tasks", 2, true, false, false},
		{"tasks", 2, false, true, false},
		{"assessments", 2, true, true, false},
	} {
		m := Manifest{Name: tc.name, ProtocolVersion: tc.protocol, Permissions: []string{modproto.PermAuditRedelivery}}
		if err := checkPermissions(m, tc.shipped, tc.verified); (err == nil) != tc.allow {
			t.Errorf("%+v admission error = %v", tc, err)
		}
		id := Identity{Name: m.Name, Protocol: m.ProtocolVersion, Permissions: m.Permissions, Bundled: tc.shipped, trusted: tc.verified}
		if id.CanAuditRedelivery() != tc.allow {
			t.Errorf("%+v dispatch disagrees", tc)
		}
	}
}
