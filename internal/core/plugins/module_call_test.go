package plugins

import (
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
)

func TestModuleCallPermissions(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "reports", Version: "1", ProtocolVersion: 2}
	for _, target := range []string{"", "*", "tasks:*", "reports", " tasks", "Tasks", "a.b", "../tasks"} {
		m.Permissions = []string{"modules.call:" + target}
		if err := checkEmbeddedManifest(m); err == nil {
			t.Errorf("accepted grant to %q", target)
		}
	}
	for _, grant := range []string{"modules.call:tasks", "modules.call:tasks-v2_aux", "iterations.images", "images.latest"} {
		m.Permissions = []string{grant}
		if err := checkEmbeddedManifest(m); err != nil {
			t.Errorf("trusted module denied %s: %v", grant, err)
		}
		for _, bundled := range []bool{false, true} {
			var denied api.UserError
			err := CheckPermissions(m, bundled)
			if !errors.As(err, &denied) || denied.Status != 403 || denied.Code != "permission_denied" || !strings.Contains(denied.Msg, grant) {
				t.Errorf("grant %q, bundled %t: got %v, want permission_denied", grant, bundled, err)
			}
		}
	}
	m.Permissions = []string{"ai.usage"}
	if err := CheckPermissions(m, true); err != nil {
		t.Errorf("existing ai.usage grant refused: %v", err)
	}
}

func TestImageTransferPermissions(t *testing.T) {
	t.Parallel()
	checkPrivateGrant(t, "stores", "images.portable")
}

func TestStoreCallbackPermissions(t *testing.T) {
	t.Parallel()
	checkPrivateGrant(t, "stores", "stores.callbacks")
}

func TestComposeCallbackPermissions(t *testing.T) {
	t.Parallel()
	checkPrivateGrant(t, "compose", "compose.callbacks")
}

func checkPrivateGrant(t *testing.T, owner, grant string) {
	t.Helper()
	for _, name := range []string{owner, "tasks", owner + "-alt"} {
		m := Manifest{Name: name, Version: "1", ProtocolVersion: 2, Permissions: []string{grant}}
		for _, tc := range []struct{ bundled, trusted bool }{
			{false, false}, {false, true}, {true, false}, {true, true},
		} {
			err := checkPermissions(m, tc.bundled, tc.trusted)
			if tc.bundled && tc.trusted {
				err = checkEmbeddedManifest(m)
			}
			if name == owner && tc.trusted && tc.bundled {
				if err != nil {
					t.Errorf("trusted %s: %v", owner, err)
				}
				continue
			}
			var denied api.UserError
			if !errors.As(err, &denied) || denied.Status != 403 || denied.Code != "permission_denied" || !strings.Contains(denied.Msg, grant) {
				t.Errorf("name=%s, bundled=%t trusted=%t: want permission_denied, got %v", name, tc.bundled, tc.trusted, err)
			}
		}
	}
}
