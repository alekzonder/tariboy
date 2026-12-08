package plugins

import (
	"fmt"
	"net/http"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// CheckPermissions rejects the manifest fields only a module shipped with the
// core may use: the agents.runtime permission, mail.legacy_key_prefixes and
// legacy_tables. A bundled manifest passes. The error is an api.UserError
// permission_denied with status 403 that names the field.
func CheckPermissions(m Manifest, bundled bool) error {
	if bundled {
		return nil
	}
	switch {
	case m.HasPermission(modproto.PermAgentsRuntime):
		return permissionDenied(m.Name, "permission "+modproto.PermAgentsRuntime)
	case len(m.Mail.LegacyKeyPrefixes) > 0:
		return permissionDenied(m.Name, "mail.legacy_key_prefixes")
	case len(m.LegacyTables) > 0:
		return permissionDenied(m.Name, "legacy_tables")
	}
	return nil
}

func permissionDenied(module, field string) error {
	return api.UserError{Code: "permission_denied", Status: http.StatusForbidden,
		Msg: fmt.Sprintf("module %s may not use %s: only modules shipped with tariboy may", module, field)}
}
