package modulehost

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func wantPermissionDenied(t *testing.T, err error, field string) {
	t.Helper()
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden {
		t.Fatalf("error = %#v, want UserError permission_denied 403", err)
	}
	if !strings.Contains(ue.Msg, field) {
		t.Fatalf("message %q does not name %s", ue.Msg, field)
	}
}

// An external module may neither send mail as a system:<component> sender
// nor place a program into <runtime>/bin; a bundled one may.
func TestCheckPermissionsRejectsSendersAndAgentBinsOfExternalModules(t *testing.T) {
	t.Parallel()
	senders := Manifest{Name: "x", Permissions: []string{modproto.PermMailSend},
		Mail: MailCaps{Send: true, Senders: []string{"system:x"}}}
	wantPermissionDenied(t, CheckPermissions(senders, false), "mail.senders")
	if err := CheckPermissions(senders, true); err != nil {
		t.Fatalf("bundled module with its own sender rejected: %v", err)
	}
	bins := Manifest{Name: "x", AgentBins: []modproto.AgentBin{{Name: "git", Exec: "git"}}}
	wantPermissionDenied(t, CheckPermissions(bins, false), "agent_bins")
	if err := CheckPermissions(bins, true); err != nil {
		t.Fatalf("bundled module with an agent program rejected: %v", err)
	}
}

// Not even a bundled module may send as a component of the core.
func TestCheckPermissionsRejectsCoreSendersOfBundledModules(t *testing.T) {
	t.Parallel()
	for _, sender := range CoreMailSenders {
		m := Manifest{Name: "x", Permissions: []string{modproto.PermMailSend},
			Mail: MailCaps{Send: true, Senders: []string{"system:x", sender}}}
		wantPermissionDenied(t, CheckPermissions(m, true), sender)
	}
}

// coreSenderRE finds a system:<component> literal in Go source.
var coreSenderRE = regexp.MustCompile(`"(system:[a-z0-9][a-z0-9_-]*)"`)

// CoreMailSenders lists every system:<component> name the core's own code
// spells out, so a new core sender cannot be left out of the list. Modules
// (internal/modules, cmd/tariboy-module-*) send as their own components.
func TestCoreMailSendersCoverTheCoreCode(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	found := map[string]string{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == "internal/modules" || strings.HasPrefix(rel, "cmd/tariboy-module-") || d.Name() == "testdata" ||
					// The test harness of the module API spells out the
					// identity of the tasks module.
					rel == "internal/testutil/moduleapitest" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range coreSenderRE.FindAllStringSubmatch(string(src), -1) {
				found[m[1]] = rel
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) == 0 {
		t.Fatal("no system sender found in the core code: the scan is broken")
	}
	for sender, file := range found {
		if !slices.Contains(CoreMailSenders, sender) {
			t.Errorf("%s uses sender %s, which CoreMailSenders does not list", file, sender)
		}
	}
}

// The bundled scripts module declares system:scripts, which is not a core
// sender.
func TestScriptsSenderIsNotACoreSender(t *testing.T) {
	t.Parallel()
	if slices.Contains(CoreMailSenders, "system:scripts") {
		t.Fatal("system:scripts is listed as a core sender; the scripts module could not install")
	}
}

// An operator install of a module with an agent program is refused and
// leaves nothing installed; the same package installs as a core module.
func TestOperatorInstallRefusesAgentBins(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	src := fakeModuleSource(t, "mod", "1.0.0", filepath.Join(t.TempDir(), "module.log"), nil)
	_, err := h.Install(src)
	wantPermissionDenied(t, err, "agent_bins")
	if list, _ := h.List(); len(list) != 0 {
		t.Fatalf("modules after a refused install = %v", list)
	}
	if _, err := installCoreModule(h, src); err != nil {
		t.Fatalf("core module install: %v", err)
	}
}

func TestRuntimeEnvironmentRequiresBundledInstall(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(cfg *HostConfig) { cfg.ModulesOff = true })
	dir := fakeModuleSource(t, "demo", "1.0.0", filepath.Join(t.TempDir(), "module.log"), nil)
	const manifest = `{"name":"demo","version":"1.0.0","protocol_version":2,"exec":"run.sh","permissions":["runtime.environment"]}`
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := h.Install(dir)
	wantPermissionDenied(t, err, "runtime.environment")
	// An external record remains external even if its on-disk manifest
	// gains the permission after installation.
	id, err := identityFor(Record{Name: "demo", ProtocolVersion: 2}, dir)
	if err != nil || id.Bundled {
		t.Fatal("external record did not keep its original identity")
	}
	if _, err := installCoreModule(h, dir); err != nil {
		t.Fatal(err)
	}
}

func TestRedeliveryAuditPermission(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "tasks", Version: "1", ProtocolVersion: 2, Permissions: []string{"audit.redelivery"}}
	for _, bundled := range []bool{false, true} {
		wantPermissionDenied(t, CheckPermissions(m, bundled), "audit.redelivery")
	}
	if err := checkEmbeddedManifest(m); err != nil {
		t.Fatalf("embedded tasks: %v", err)
	}
	m.Name = "scripts"
	wantPermissionDenied(t, checkEmbeddedManifest(m), "audit.redelivery")
}
