package modulehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modulemanifest"
)

const goodManifest = `{
  "name": "echo",
  "version": "0.1.0",
  "protocol_version": 1,
  "types": ["mail-source", "mail-sink"],
  "exec": "echo.py",
  "description": "echo module",
  "mail": {"send": true, "receive": true}
}`

func TestParseAndValidate(t *testing.T) {
	t.Parallel()
	m, err := ParseManifest([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "echo" || m.ProtocolVersion != 1 || !m.HasType("mail-sink") {
		t.Fatalf("manifest = %+v", m)
	}
	if !m.Mail.Send || !m.Mail.Receive {
		t.Fatalf("mail = %+v", m.Mail)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	t.Parallel()
	base := func() Manifest { m, _ := ParseManifest([]byte(goodManifest)); return m }
	cases := map[string]func(*Manifest){
		"bad name":                       func(m *Manifest) { m.Name = "Echo Module!" },
		"empty name":                     func(m *Manifest) { m.Name = "" },
		"abs exec":                       func(m *Manifest) { m.Exec = "/usr/bin/evil" },
		"escaping exec":                  func(m *Manifest) { m.Exec = "../../evil" },
		"empty exec":                     func(m *Manifest) { m.Exec = "" },
		"unknown type":                   func(m *Manifest) { m.Types = []string{"mail-source", "wat"} },
		"no types":                       func(m *Manifest) { m.Types = nil },
		"bad protocol":                   func(m *Manifest) { m.ProtocolVersion = 2 },
		"reserved version active marker": func(m *Manifest) { m.Version = "active-version" },
		"reserved version logs":          func(m *Manifest) { m.Version = "logs" },
		"reserved version workdir":       func(m *Manifest) { m.Version = "workdir" },
		"reserved version socket":        func(m *Manifest) { m.Version = "module.sock" },
		"abs prompt":                     func(m *Manifest) { m.Prompt = "/etc/passwd" },
		"escaping prompt":                func(m *Manifest) { m.Prompt = "../../secret.md" },
		"send without mail-source":       func(m *Manifest) { m.Types = []string{"mail-sink"} },
		"receive without mail-sink":      func(m *Manifest) { m.Types = []string{"mail-source"} },
		"old channel type":               func(m *Manifest) { m.Types = []string{"channel-source"} },
	}
	for name, mutate := range cases {
		m := base()
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", name)
		}
	}
}

func TestValidateRejectsOperatorCommandWithoutAction(t *testing.T) {
	t.Parallel()
	m, err := ParseManifest([]byte(`{
  "name":"telegram","version":"0.1.0","protocol_version":1,
  "types":["mail-source"],"exec":"telegram",
  "mail":{"send":true},
  "operator_commands":[{"path":"configure","summary":"Configure Telegram","action":""}]
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err == nil {
		t.Fatal("operator command without action should be rejected")
	}
}

func TestValidateOperatorContributions(t *testing.T) {
	t.Parallel()
	valid := `{
  "name":"telegram","version":"0.1.0","protocol_version":1,
  "types":["mail-source","mail-sink"],"exec":"telegram",
  "mail":{"send":true},
  "operator_commands":[{
    "path":"configure","summary":"Configure Telegram","action":"configure",
    "args":[
      {"name":"token","flag":"token-file","type":"secret-file","help":"token file"},
      {"name":"allowed_uids","flag":"allowed-uids","type":"integer-list","required":true}
    ]
  }],
  "settings":{
    "title":"Telegram",
    "status":[{"name":"token_configured","label":"Token configured"}],
    "sections":[{
      "title":"Bot",
      "fields":[
        {"name":"token","label":"Bot token","type":"password"},
        {"name":"allowed_uids","label":"Allowed UIDs","type":"integer-list"}
      ],
      "actions":[{"label":"Save","action":"configure","fields":["token","allowed_uids"]}]
    }]
  }
}`
	m, err := ParseManifest([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid operator contributions rejected: %v", err)
	}
	duplicateField := m
	duplicateField.Settings.Sections = append(duplicateField.Settings.Sections, SettingSection{
		Title: "Duplicate", Fields: []SettingField{{Name: "token", Label: "Again", Type: "password"}},
	})
	if err := duplicateField.Validate(); err == nil {
		t.Fatal("settings fields shared by the form must be globally unique")
	}

	cases := map[string]string{
		"absolute command path":    strings.Replace(valid, `"path":"configure"`, `"path":"telegram.configure"`, 1),
		"missing command summary":  strings.Replace(valid, `"summary":"Configure Telegram"`, `"summary":""`, 1),
		"unsupported arg type":     strings.Replace(valid, `"type":"integer-list"`, `"type":"json"`, 1),
		"secret without flag":      strings.Replace(valid, `"flag":"token-file"`, `"flag":""`, 1),
		"unsupported setting type": strings.Replace(valid, `"type":"password"`, `"type":"html"`, 1),
		"unknown action field":     strings.Replace(valid, `"fields":["token","allowed_uids"]`, `"fields":["missing"]`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			m, err := ParseManifest([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Validate(); err == nil {
				t.Fatal("invalid contribution should be rejected")
			}
		})
	}
}

func TestValidateOperatorActionData(t *testing.T) {
	t.Parallel()
	m, err := ParseManifest([]byte(`{
  "name":"telegram","version":"0.1.0","protocol_version":1,
  "types":["mail-source"],"exec":"telegram",
  "mail":{"send":true},
  "operator_commands":[{
    "path":"configure","summary":"Configure","action":"configure",
    "args":[
      {"name":"token","flag":"token-file","type":"secret-file"},
      {"name":"allowed_uids","flag":"allowed-uids","type":"integer-list","required":true}
    ]
  }]
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ValidateOperatorAction("configure", map[string]any{"allowed_uids": []int64{1, 2}}); err != nil {
		t.Fatalf("valid action data rejected: %v", err)
	}
	if err := m.ValidateOperatorAction("configure", map[string]any{}); err == nil {
		t.Fatal("missing required field should be rejected")
	}
	if err := m.ValidateOperatorAction("configure", map[string]any{"allowed_uids": []int64{1}, "admin": true}); err == nil {
		t.Fatal("unknown field should be rejected")
	}
	if err := m.ValidateOperatorAction("legacy", map[string]any{"opaque": true}); err != nil {
		t.Fatalf("undeclared legacy action rejected: %v", err)
	}
	settingsOnly := Manifest{Name: "settings", Settings: &SettingsContribution{Sections: []SettingSection{{
		Fields:  []SettingField{{Name: "chat_id", Type: "string", Required: true}},
		Actions: []SettingAction{{Action: "setup", Fields: []string{"chat_id"}}},
	}}}}
	if err := settingsOnly.ValidateOperatorAction("setup", map[string]any{}); err == nil {
		t.Fatal("missing settings-required field should be rejected")
	}
}

func TestLoadManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(goodManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(dir)
	if err != nil || m.Name != "echo" {
		t.Fatalf("load = %+v err=%v", m, err)
	}
	if _, err := LoadManifest(t.TempDir()); err == nil {
		t.Fatal("missing module.json should error")
	}
}

const promptManifest = `{
  "name": "sample-module",
  "version": "0.1.0",
  "protocol_version": 1,
  "types": ["tool"],
  "exec": "module.py",
  "description": "sample module",
  "prompt": "PROMPT.md"
}`

func TestLoadPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(promptManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PROMPT.md"), []byte("## Sample guidance"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, ok, err := LoadPrompt(dir)
	if err != nil || !ok || body != "## Sample guidance" {
		t.Fatalf("LoadPrompt = %q ok=%v err=%v", body, ok, err)
	}

	// A module that declares no prompt resolves to ok=false, no error.
	noprompt := t.TempDir()
	if err := os.WriteFile(filepath.Join(noprompt, "module.json"), []byte(goodManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadPrompt(noprompt); ok || err != nil {
		t.Fatalf("no-prompt module: ok=%v err=%v", ok, err)
	}

	// Declared but missing file is an error.
	miss := t.TempDir()
	if err := os.WriteFile(filepath.Join(miss, "module.json"), []byte(promptManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrompt(miss); err == nil {
		t.Fatal("missing prompt file should error")
	}
}

func TestResolveInstalledRequiresActiveVersion(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "echo")
	for version, manifest := range map[string]string{
		"":              goodManifest, // A copied manifest at the root must never be selected.
		"wrong-version": goodManifest,
		"0.1.0":         promptManifest, // Right version, wrong name.
	} {
		path := filepath.Join(dir, version)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, manifestFile), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(marker string, wantErr bool) {
		t.Helper()
		for kind, resolve := range map[string]func(string) (ResolvedCapability, error){
			"prompt": ResolveInstalled(root), "metadata": ResolveInstalledMetadata(root),
		} {
			if got, err := resolve("echo"); got.Installed || (err != nil) != wantErr {
				t.Errorf("%s with marker %q = %+v, err=%v", kind, marker, got, err)
			}
		}
	}
	check("missing", false)
	for _, marker := range []string{"", ".", "..", "logs", "wrong-version", "0.1.0"} {
		if err := writeActiveVersion(dir, marker); err != nil {
			t.Fatal(err)
		}
		check(marker, true)
	}
	marker := filepath.Join(dir, activeVersionFile)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	check("directory", true)
}

func TestResolveInstalledReadsDeclaredPrompt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pdir := filepath.Join(root, "sample-module", "0.1.0")
	if err := writeActiveVersion(filepath.Dir(pdir), "0.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "module.json"), []byte(promptManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "PROMPT.md"), []byte("BD PROMPT"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := ResolveInstalled(root)

	got, err := resolve("sample-module")
	if err != nil || !got.Installed || !got.HasPrompt || got.Prompt != "BD PROMPT" {
		t.Fatalf("resolve sample module = %+v err=%v", got, err)
	}
	// A builtin capability with no installed module directory remains absent.
	if got, err := resolve("context"); got.Installed || err != nil {
		t.Fatalf("resolve context: got=%+v err=%v", got, err)
	}
	// A path-traversal name never touches the filesystem.
	if _, err := resolve("../sample-module"); err == nil {
		t.Fatal("resolve traversal succeeded")
	}
}

func TestResolveInstalledDistinguishesPromptlessModuleFromMissing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "issue-provider", "1.0.0")
	if err := writeActiveVersion(filepath.Dir(dir), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "name":"issue-provider","version":"1.0.0","protocol_version":1,
  "types":["mail-source"],"exec":"issue-provider",
  "mail":{"send":true}
}`
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	resolve := ResolveInstalled(root)
	got, err := resolve("issue-provider")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Installed || got.HasPrompt || got.Prompt != "" {
		t.Fatalf("promptless installed module = %+v", got)
	}
	missing, err := resolve("missing-provider")
	if err != nil {
		t.Fatal(err)
	}
	if missing.Installed || missing.HasPrompt || missing.Prompt != "" {
		t.Fatalf("missing module = %+v", missing)
	}
}

func TestReservedDirNamesCoverHostPaths(t *testing.T) {
	t.Parallel()
	h := &Host{cfg: HostConfig{ModulesDir: t.TempDir()}}
	for _, path := range []string{h.workdir("echo"), filepath.Dir(h.logPath("echo"))} {
		if filepath.Dir(path) != h.dir("echo") || !reservedDirName(filepath.Base(path)) {
			t.Errorf("host path %q is not a reserved entry of the module directory", path)
		}
	}
	for _, name := range modulemanifest.ReservedDirNames {
		m, _ := ParseManifest([]byte(goodManifest))
		m.Version = name
		if err := m.Validate(); err == nil {
			t.Errorf("version %q accepted, want reserved-name rejection", name)
		}
	}
}

func TestManifestCannotClaimHostState(t *testing.T) {
	t.Parallel()
	m, err := validatedManifest([]byte(`{"name":"tasks","version":"1","protocol_version":2,"exec":"run","State":{"TrustedService":true,"pinnedProvider":"tasks","OperatorDeadlines":{"GET /api/tasks":"caller"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.State.Pinned(m.Name, m.ProtocolVersion) || m.State.TrustedService || m.State.OperatorDeadlines != nil || m.State.ServiceLife != nil {
		t.Fatal("disk declaration acquired host state")
	}
	pinned, err := TasksManifest("1")
	if err != nil {
		t.Fatal(err)
	}
	if !pinned.State.Pinned(pinned.Name, pinned.ProtocolVersion) || pinned.State.Pinned("other", pinned.ProtocolVersion) {
		t.Fatal("pinned identity must match its owner")
	}
}
