package plugins

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestCheckPermissionsRejectsPrivilegedFieldsOfExternalModules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		m     Manifest
		field string
	}{
		{"agents.runtime", Manifest{Name: "x", Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRuntime}}, "agents.runtime"},
		{"legacy key prefixes", Manifest{Name: "x", Mail: MailCaps{LegacyKeyPrefixes: []string{"script-run:"}}}, "mail.legacy_key_prefixes"},
		{"legacy tables", Manifest{Name: "x", LegacyTables: []string{"scripts"}}, "legacy_tables"},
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
	plain := Manifest{Name: "x", Permissions: []string{modproto.PermMailSend, modproto.PermAgentsRead}}
	if err := CheckPermissions(plain, false); err != nil {
		t.Errorf("ordinary external manifest rejected: %v", err)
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
