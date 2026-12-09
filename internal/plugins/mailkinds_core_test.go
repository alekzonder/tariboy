package plugins

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	scriptsmodule "github.com/alekzonder/tariboy/internal/modules/scripts"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/version"
)

// sentKindRE finds a dotted letter kind spelled out as the value of a kind
// field, variable or constant (Kind: "x.y", kind = "x.y", KindGoal = "x.y")
// or of a "kind" key of a JSON body ("kind": "x.y").
var sentKindRE = regexp.MustCompile(`(?:\b[Kk]ind[A-Za-z]*|"kind")\s*(?::|=|:=)\s*"([a-z][a-z0-9_]*\.[a-z][a-z0-9_]*)"`)

// shippedModuleManifests are the manifests of the modules the daemon ships:
// the bundled scripts module and the embedded tasks module.
func shippedModuleManifests() []modproto.Manifest {
	return []modproto.Manifest{scriptsmodule.Manifest(version.Version), tasksmodule.Manifest(version.Version)}
}

// shippedSenders maps a source directory to the shipped module or plugin
// whose code it is; code outside them is the core's (CoreKindOwner).
var shippedSenders = map[string]string{
	"internal/modules/scripts":    "scripts",
	"cmd/tariboy-module-scripts":  "scripts",
	"internal/modules/tasks":      "tasks",
	"internal/tasks":              "tasks",
	"internal/tasknotify":         "tasks",
	"internal/taskgoal":           "tasks",
	"internal/telegramplugin":     "telegram",
	"cmd/tariboy-plugin-telegram": "telegram",
}

// senderOf is the shipped module or plugin whose code the file rel (slash
// separated, from the repository root) is, or CoreKindOwner.
func senderOf(rel string) string {
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if name, ok := shippedSenders[dir]; ok {
			return name
		}
	}
	return CoreKindOwner
}

// sentKind is a dotted letter kind the scan found in a file.
type sentKind struct{ file, kind string }

// Every dotted letter kind the core or a shipped module or plugin sends is
// the core's (CoreMailKinds) or declared by a shipped module, so no operator
// module can claim it and act on its letters; and it is the sender's own: a
// shipped module or plugin that sent a kind another one owns would be
// refused by mail/send (CheckSendKind).
func TestSentMailKindsAreCoreOrDeclaredByAShippedModule(t *testing.T) {
	t.Parallel()
	owners := map[string]string{}
	for _, m := range shippedModuleManifests() {
		for _, k := range m.Mail.Kinds {
			owners[k.Kind] = m.Name
		}
	}
	for _, kind := range CoreMailKinds {
		owners[kind] = CoreKindOwner
	}
	found := scanSentKinds(t)
	for _, kind := range []string{"budget.warn", "schedule.fire", "script.result", "task.goal"} {
		if !slices.ContainsFunc(found, func(s sentKind) bool { return s.kind == kind }) {
			t.Fatalf("the scan found no %s: it is broken (found %v)", kind, found)
		}
	}
	for _, s := range found {
		owner, ok := owners[s.kind]
		switch {
		case !ok:
			t.Errorf("%s sends letter kind %s, which neither CoreMailKinds lists nor a shipped module declares", s.file, s.kind)
		case owner != senderOf(s.file):
			t.Errorf("%s (%s) sends letter kind %s, which belongs to %s", s.file, senderOf(s.file), s.kind, owner)
		}
	}
}

// scanSentKinds returns every dotted letter kind spelled out in the non-test
// Go code under internal/ and cmd/.
func scanSentKinds(t *testing.T) []sentKind {
	t.Helper()
	root := filepath.Join("..", "..")
	var found []sentKind
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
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
			rel, _ := filepath.Rel(root, path)
			for _, line := range strings.Split(string(src), "\n") {
				// The kind of a long operation is not a letter kind.
				if strings.Contains(line, "operations.Spec{") {
					continue
				}
				for _, m := range sentKindRE.FindAllStringSubmatch(line, -1) {
					found = append(found, sentKind{file: filepath.ToSlash(rel), kind: m[1]})
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

// installBundledScripts installs the real manifest of the scripts module the
// way the daemon installs a bundled module.
func installBundledScripts(t *testing.T, h *Host) {
	t.Helper()
	m := scriptsmodule.Manifest(version.Version)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := map[string]string{"plugin.json": string(raw), m.Exec: "#!/bin/sh\n"}
	for _, bin := range m.AgentBins {
		files[bin.Exec] = "#!/bin/sh\n"
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := installCoreModule(h, dir); err != nil {
		t.Fatalf("install of the bundled scripts module: %v", err)
	}
}

// An operator module may not claim script.result, the kind of the bundled
// scripts module.
func TestOperatorModuleMayNotClaimTheScriptResultKind(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	installBundledScripts(t, h)
	_, err := h.Install(writeModuleSource(t, kindModuleJSON("claimer", "1.0.0", "script.result", "")))
	ue := wantUserError(t, err, "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, `mail kind "script.result"`) || !strings.Contains(ue.Msg, "plugin scripts") {
		t.Fatalf("message %q does not name script.result and the scripts module", ue.Msg)
	}
}
