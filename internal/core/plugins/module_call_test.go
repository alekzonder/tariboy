package plugins

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestServiceApproval(t *testing.T) {
	h, _, store := newHost(t, nameRunner{})
	t.Cleanup(h.StopAll)
	h.cfg.ModulesOff = true
	const first, second = "services.call:data:report.read", "services.call:data:report.list"
	const raw = `{"name":"consumer","version":"1","protocol_version":2,"exec":"run.sh","permissions":["` + first + `","` + second + `"]}`
	src := writeModuleSource(t, raw)
	for _, grants := range [][]string{nil, {first}, {first, first}, {first, second, second}, {first, "services.call:data:*"}, {first, "modules.call:data"}} {
		_, err := h.Install(src, grants...)
		wantUserError(t, err, "permission_denied", 403)
	}
	if _, err := installCoreModule(h, src); err == nil {
		t.Fatal("bundled path approved permissions")
	}
	if _, err := os.Stat(h.dir("consumer")); !os.IsNotExist(err) {
		t.Fatal("unapproved installation placed files")
	}
	if _, err := h.Install(src, second, first); err != nil {
		t.Fatal(err)
	}
	next := writeModuleSource(t, strings.Replace(raw, `"1"`, `"2"`, 1))
	if _, err := h.Install(next); err == nil {
		t.Fatal("upgrade inherited grants")
	}
	failInserts(t, store, "module_approvals", "2")
	if _, err := h.Install(next, first, second); err == nil || !strings.Contains(err.Error(), "forced") {
		t.Fatalf("rollback: %v", err)
	}
	// Fail after the new approval and active version both reached SQLite.
	marker := blockMarker(t, h, "consumer", true)
	upgrade := writeModuleSource(t, strings.Replace(strings.Replace(raw, `"1"`, `"3"`, 1), second, "services.call:data:report.write", 1))
	if _, err := h.Install(upgrade, first, "services.call:data:report.write"); err == nil || !strings.Contains(err.Error(), marker) {
		t.Fatalf("marker failure: %v", err)
	}
	h.StopAll()
	h = reopenHost(t, h)
	records, err := store.List()
	if err != nil || len(records) != 1 || records[0].Version != "1" {
		t.Fatalf("records %v %v", records, err)
	}
	dir := h.versionDir("consumer", "1")
	id, err := identityFor(records[0], dir)
	if err != nil || !id.Approved(first) || !id.Approved(second) || id.Approved("services.call:other:report.read") {
		t.Fatalf("identity %+v, %v", id, err)
	}
	if err := os.WriteFile(filepath.Join(dir, legacyManifestFile), []byte(raw+" "), 0600); err != nil {
		t.Fatal(err)
	}
	rec, _, err := store.Get("consumer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identityFor(rec, dir); err == nil {
		t.Fatal("accepted changed manifest")
	}
	if err := h.Remove("consumer"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRow("SELECT count(*) FROM module_approvals").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err := h.Install(src); err == nil {
		t.Fatal("reinstall inherited grants")
	}
}

func TestServiceGrantValidation(t *testing.T) {
	for _, grant := range []string{"services.call:data:*", "services.call:data", "services.call:consumer:report.read", "services.call:data:report.read:more", "modules.call:data"} {
		h, _, _ := newHost(t, nameRunner{})
		t.Cleanup(h.StopAll)
		src := writeModuleSource(t, `{"name":"consumer","version":"1","protocol_version":2,"exec":"run.sh","permissions":["`+grant+`"]}`)
		if _, err := h.Install(src, grant); err == nil {
			t.Errorf("accepted %s", grant)
		}
	}
}

func TestPublicProviderLifetime(t *testing.T) {
	announced := make(chan (<-chan struct{}), 1)
	h := moduleHost(t, func(cfg *HostConfig) {
		cfg.OnModuleState = func(m Manifest, running bool) error {
			if running {
				announced <- m.State.ServiceLife
			}
			return nil
		}
	})
	src := fakeModuleSource(t, "data", "1.0.0", filepath.Join(t.TempDir(), "module.log"), nil)
	m, err := LoadManifest(src)
	if err != nil {
		t.Fatal(err)
	}
	route := validServiceRoute()
	route.Public = true
	m.API.ServiceRoutes = append(m.API.ServiceRoutes, route)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, legacyManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installCoreModule(h, src); err != nil {
		t.Fatal(err)
	}
	select {
	case life := <-announced:
		select {
		case <-life:
			t.Fatal("provider already revoked")
		default:
		}
		if _, err := h.Disable("data"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-life:
		default:
			t.Fatal("provider lifetime was not revoked")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no public provider registration")
	}
}

func TestUIApprovalLifetime(t *testing.T) {
	t.Parallel()
	announced := make(chan Manifest, 2)
	h := moduleHost(t, func(cfg *HostConfig) {
		cfg.OnModuleState = func(m Manifest, active bool) error {
			if active {
				announced <- m
			}
			return nil
		}
	})
	src := fakeModuleSource(t, "data", "1", filepath.Join(t.TempDir(), "module.log"), nil)
	const grant = "ui.display"
	raw := []byte(`{"name":"data","version":"1","protocol_version":2,"exec":"run.sh","permissions":["ui.display"]}`)
	if err := os.WriteFile(filepath.Join(src, legacyManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, grants := range [][]string{nil, {grant, grant}, {grant, "extra"}} {
		_, err := h.Install(src, grants...)
		wantUserError(t, err, "permission_denied", 403)
	}
	if _, err := h.Install(src, grant); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-announced:
		if m.State.UIActive == nil || !m.State.UIActive() {
			t.Fatal("missing approved registration")
		}
		for _, value := range []string{"", grant} {
			if _, err := h.cfg.Store.db.Exec("UPDATE module_approvals SET grants=? WHERE name='data'", value); err != nil {
				t.Fatal(err)
			}
			if m.State.UIActive() != (value == grant) {
				t.Fatal("registration ignored changed approval")
			}
		}
		if _, err := h.Disable("data"); err != nil {
			t.Fatal(err)
		}
		if m.State.UIActive() {
			t.Fatal("disabled registration still active")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no registration")
	}
	dir := h.versionDir("data", "1")
	if err := os.WriteFile(filepath.Join(dir, legacyManifestFile), append(raw, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	rec, _, err := h.cfg.Store.Get("data")
	if err != nil {
		t.Fatal(err)
	}
	_, err = identityFor(rec, dir)
	wantUserError(t, err, "permission_denied", 403)
}
