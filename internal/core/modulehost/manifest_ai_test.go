package modulehost

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TestManifestKnowsAIPermissionsAndEvent: a protocol 2 manifest may declare
// the permissions ai.limits and ai.usage and the event ai.limit.exhausted.
func TestManifestKnowsAIPermissionsAndEvent(t *testing.T) {
	t.Parallel()
	m := mailKindsModule()
	m.Permissions = append(m.Permissions, modproto.PermAILimits, modproto.PermAIUsage)
	m.Events = []string{modproto.EventAILimitExhausted}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest with the AI permissions and event rejected: %v", err)
	}
}

// TestCheckPermissionsAIOfBundledModulesOnly: an external module may declare
// neither AI permission nor the exhausted-limit event; a bundled one may,
// but the event only together with ai.limits.
func TestCheckPermissionsAIOfBundledModulesOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		m     Manifest
		field string
	}{
		{"ai.limits", Manifest{Name: "x", Permissions: []string{modproto.PermAILimits}}, modproto.PermAILimits},
		{"ai.usage", Manifest{Name: "x", Permissions: []string{modproto.PermAIUsage}}, modproto.PermAIUsage},
		{"event alone", Manifest{Name: "x", Events: []string{modproto.EventAILimitExhausted}}, modproto.EventAILimitExhausted},
	}
	for _, tc := range tests {
		err := CheckPermissions(tc.m, false)
		var ue api.UserError
		if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden {
			t.Errorf("%s: error = %#v; want UserError permission_denied 403", tc.name, err)
			continue
		}
		if !strings.Contains(ue.Msg, tc.field) {
			t.Errorf("%s: message %q does not name %s", tc.name, ue.Msg, tc.field)
		}
	}
	bundled := Manifest{Name: "x", Permissions: []string{modproto.PermAILimits, modproto.PermAIUsage},
		Events: []string{modproto.EventAILimitExhausted}}
	if err := CheckPermissions(bundled, true); err != nil {
		t.Errorf("bundled manifest with the AI permissions and event rejected: %v", err)
	}
	eventOnly := Manifest{Name: "x", Permissions: []string{modproto.PermAIUsage}, Events: []string{modproto.EventAILimitExhausted}}
	err := CheckPermissions(eventOnly, true)
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || !strings.Contains(ue.Msg, modproto.EventAILimitExhausted) ||
		!strings.Contains(ue.Msg, modproto.PermAILimits) {
		t.Errorf("bundled event without ai.limits: error = %#v; want permission_denied naming the event and ai.limits", err)
	}
}
