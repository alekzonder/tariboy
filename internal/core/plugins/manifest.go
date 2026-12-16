package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/plugincaps"
	"github.com/alekzonder/tariboy/internal/safefs"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ProtocolVersion is the protocol 1 plugin protocol. Protocol 2 is
// modproto.ProtocolV2; a manifest or handshake of any other value is rejected.
const ProtocolVersion = 1

// Entries a plugin's name directory keeps beside its version directories.
const (
	activeVersionFile = "active-version"
	logsDirName       = "logs"
	workdirName       = "workdir"
	socketFileName    = "plugin.sock"
	// disabledMarkerFile exists while the plugin is disabled. The enabled
	// column is the source of truth; the marker lets tools without database
	// access see the state.
	disabledMarkerFile = "disabled"
	// embeddedDirName is the working directory of an embedded module, apart
	// from the workdir of an operator plugin of the same name.
	embeddedDirName = "embedded"
)

// reservedDirNames lists the entries above. A manifest version may not use
// one of them, and a layout migration never copies them into a version.
var reservedDirNames = []string{activeVersionFile, logsDirName, workdirName, socketFileName, disabledMarkerFile, embeddedDirName}

func reservedDirName(name string) bool { return slices.Contains(reservedDirNames, name) }

// ValidName reports whether name is a legal plugin name (the same pattern the
// manifest enforces). It is the single source of truth reused by the host
// primitives and the CLI handlers to refuse path-traversal names such as
// "../victim" — never duplicate the regex, call this instead.
func ValidName(name string) bool { return modproto.ValidModuleName(name) }

var knownTypes = map[string]bool{
	"mail-source": true, // sends letters through POST /api/plugin/mail
	"mail-sink":   true, // receives the letters of its inbox at /deliver
	"harness":     true, // accepted; the daemon connects nothing to it yet
	"tool":        true, // accepted; the daemon connects nothing to it yet
}

// MailCaps is a plugin's declared mail surface: Send lets it send letters as
// plugin:<name>, Receive lets the daemon deliver the letters of its inbox.
type MailCaps struct {
	Send    bool `json:"send"`
	Receive bool `json:"receive"`
	// Senders are the system:<component> names a protocol 2 module may send as.
	Senders []string `json:"senders,omitempty"`
	// LegacyKeyPrefixes are idempotency key prefixes of moved data that stay
	// unprefixed. Protocol 2 only.
	LegacyKeyPrefixes []string `json:"legacy_key_prefixes,omitempty"`
	// Kinds are the letter kinds a protocol 2 module owns.
	Kinds []modproto.MailKind `json:"kinds,omitempty"`
	// AddressSchemes are the recipient schemes a protocol 2 module registers
	// addresses of.
	AddressSchemes []string `json:"address_schemes,omitempty"`
}

type OperatorCommand struct {
	Path    string        `json:"path"`
	Summary string        `json:"summary"`
	Action  string        `json:"action"`
	Args    []OperatorArg `json:"args,omitempty"`
}

type OperatorArg struct {
	Name     string `json:"name"`
	Flag     string `json:"flag,omitempty"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
	Help     string `json:"help,omitempty"`
}

type SettingsContribution struct {
	Title    string           `json:"title"`
	Status   []SettingStatus  `json:"status,omitempty"`
	Sections []SettingSection `json:"sections,omitempty"`
}

type SettingStatus struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

type SettingSection struct {
	Title   string          `json:"title"`
	Fields  []SettingField  `json:"fields,omitempty"`
	Actions []SettingAction `json:"actions,omitempty"`
}

type SettingField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
	Help     string `json:"help,omitempty"`
}

type SettingAction struct {
	Label  string   `json:"label"`
	Action string   `json:"action"`
	Fields []string `json:"fields,omitempty"`
}

// Manifest describes a version of an installed package.
type Manifest struct {
	Name             string                `json:"name"`
	Version          string                `json:"version"`
	ProtocolVersion  int                   `json:"protocol_version"`
	Types            []string              `json:"types"`
	Exec             string                `json:"exec"`
	Description      string                `json:"description"`
	Commands         []string              `json:"commands,omitempty"`
	OperatorCommands []OperatorCommand     `json:"operator_commands,omitempty"`
	Settings         *SettingsContribution `json:"settings,omitempty"`
	Mail             MailCaps              `json:"mail"`
	// Prompt names a Markdown file, relative to the plugin dir, holding the
	// system-prompt fragment this plugin contributes to an image that includes
	// it. Optional. Kept with the plugin so plugin-tied guidance is owned by the
	// plugin, not hardcoded in the daemon's builtin capability table.
	Prompt string `json:"prompt,omitempty"`

	// ServiceLife closes when the serving process loses its token. Only the host sets it.
	ServiceLife    <-chan struct{} `json:"-"`
	TrustedService bool            `json:"-"`

	// OperatorDeadlines is set by the host for exact METHOD /path patterns.
	OperatorDeadlines map[string]modproto.OperatorDeadline `json:"-"`
	pinnedProvider    string

	// The fields below belong to protocol 2 (modproto.Manifest) and are
	// rejected in a protocol 1 manifest. Their JSON names equal modproto's.
	Requires     modproto.Requires           `json:"requires,omitzero"`
	Permissions  []string                    `json:"permissions,omitempty"`
	AgentFields  []string                    `json:"agent_fields,omitempty"`
	Capabilities []string                    `json:"capabilities,omitempty"`
	API          modproto.API                `json:"api,omitzero"`
	AgentBins    []modproto.AgentBin         `json:"agent_bins,omitempty"`
	Hooks        []string                    `json:"hooks,omitempty"`
	Events       []string                    `json:"events,omitempty"`
	Publishes    []modproto.EventDeclaration `json:"publishes,omitempty"`
	AgentData    []modproto.AgentData        `json:"agent_data,omitempty"`
	LegacyTables []string                    `json:"legacy_tables,omitempty"`
	UI           json.RawMessage             `json:"ui,omitempty"`
}

// Pinned reports whether the host supplied the declaration for this owner.
func (m Manifest) Pinned() bool {
	return m.pinnedProvider != "" && m.pinnedProvider == m.Name && m.ProtocolVersion == modproto.ProtocolV2
}

func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse module manifest: %w", err)
	}
	return m, nil
}

// ManifestOf reads a module's manifest as the host reads a package manifest: through
// JSON and ParseManifest. A module the daemon serves in its own process has no
// manifest file. The daemon and the CLI read its manifest from code this way.
func ManifestOf(m modproto.Manifest) (Manifest, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(raw)
}

// Validate is the security gate for what the daemon will spawn.
func (m Manifest) Validate() error {
	return m.validate(true)
}

// validate is Validate; needExec false leaves out only the check that exec
// is set, for an embedded module, which the daemon serves in its own process.
func (m Manifest) validate(needExec bool) error {
	if err := m.validateIdentity(); err != nil {
		return err
	}
	if needExec && m.Exec == "" {
		return fmt.Errorf("plugin %s has no exec", m.Name)
	}
	if err := m.validateContributions(); err != nil {
		return err
	}
	if err := m.validatePaths(); err != nil {
		return err
	}
	if m.Mail.Send && !m.IsModule() && !m.HasType("mail-source") {
		return fmt.Errorf("plugin %s declares mail.send without type mail-source", m.Name)
	}
	if m.Mail.Receive && !m.HasType("mail-sink") {
		return fmt.Errorf("plugin %s declares mail.receive without type mail-sink", m.Name)
	}
	if m.IsModule() {
		return m.validateV2()
	}
	return nil
}

// validateIdentity checks the name, the version, the protocol and the
// declared types, in that order.
func (m Manifest) validateIdentity() error {
	if !ValidName(m.Name) {
		return fmt.Errorf("invalid plugin name %q (want ^[a-z0-9][a-z0-9_-]*$)", m.Name)
	}
	if m.Version == "" || strings.ContainsAny(m.Version, `/\\`) || m.Version == "." || m.Version == ".." || reservedDirName(m.Version) {
		return fmt.Errorf("plugin %s has invalid version %q", m.Name, m.Version)
	}
	switch m.ProtocolVersion {
	case ProtocolVersion:
		if m.hasV2Sections() {
			return fmt.Errorf("plugin %s declares protocol_version 1 but has protocol 2 sections", m.Name)
		}
		if len(m.Types) == 0 {
			return fmt.Errorf("plugin %s declares no types", m.Name)
		}
	case modproto.ProtocolV2:
	default:
		return fmt.Errorf("unsupported protocol_version %d (daemon speaks %d and %d)", m.ProtocolVersion, ProtocolVersion, modproto.ProtocolV2)
	}
	for _, t := range m.Types {
		if !knownTypes[t] {
			return fmt.Errorf("plugin %s declares unknown type %q", m.Name, t)
		}
	}
	return nil
}

// validatePaths checks that exec and prompt stay inside the plugin dir.
func (m Manifest) validatePaths() error {
	if filepath.IsAbs(m.Exec) {
		return fmt.Errorf("plugin %s exec must be relative to the plugin dir, got absolute %q", m.Name, m.Exec)
	}
	clean := filepath.Clean(m.Exec)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("plugin %s exec escapes the plugin dir: %q", m.Name, m.Exec)
	}
	if m.Prompt == "" {
		return nil
	}
	if filepath.IsAbs(m.Prompt) {
		return fmt.Errorf("plugin %s prompt must be relative to the plugin dir, got absolute %q", m.Name, m.Prompt)
	}
	pc := filepath.Clean(m.Prompt)
	if pc == ".." || strings.HasPrefix(pc, ".."+string(filepath.Separator)) {
		return fmt.Errorf("plugin %s prompt escapes the plugin dir: %q", m.Name, m.Prompt)
	}
	return nil
}

func (m Manifest) validateContributions() error {
	if err := m.validateOperatorCommands(); err != nil {
		return err
	}
	if m.Settings == nil {
		return nil
	}
	return m.validateSettings()
}

func (m Manifest) validateOperatorCommands() error {
	seenCommands := map[string]bool{}
	for _, command := range m.OperatorCommands {
		if command.Path == "" || strings.HasPrefix(command.Path, m.Name+".") {
			return fmt.Errorf("plugin %s has invalid relative operator command path %q", m.Name, command.Path)
		}
		for _, part := range strings.Split(command.Path, ".") {
			if !ValidName(part) {
				return fmt.Errorf("plugin %s has invalid operator command path %q", m.Name, command.Path)
			}
		}
		if seenCommands[command.Path] {
			return fmt.Errorf("plugin %s declares operator command %q more than once", m.Name, command.Path)
		}
		seenCommands[command.Path] = true
		if command.Summary == "" {
			return fmt.Errorf("plugin %s operator command %q has no summary", m.Name, command.Path)
		}
		if !ValidName(command.Action) {
			return fmt.Errorf("plugin %s operator command %q has invalid action %q", m.Name, command.Path, command.Action)
		}
		if err := m.validateOperatorArgs(command); err != nil {
			return err
		}
	}
	return nil
}

func (m Manifest) validateOperatorArgs(command OperatorCommand) error {
	commandTypes := map[string]bool{"string": true, "integer": true, "integer-list": true, "boolean": true, "secret-file": true}
	seenArgs, seenFlags := map[string]bool{}, map[string]bool{}
	for _, arg := range command.Args {
		if !ValidName(arg.Name) || !commandTypes[arg.Type] {
			return fmt.Errorf("plugin %s operator command %q has invalid argument %q", m.Name, command.Path, arg.Name)
		}
		if seenArgs[arg.Name] {
			return fmt.Errorf("plugin %s operator command %q repeats argument %q", m.Name, command.Path, arg.Name)
		}
		seenArgs[arg.Name] = true
		if arg.Flag != "" {
			if !ValidName(arg.Flag) || seenFlags[arg.Flag] {
				return fmt.Errorf("plugin %s operator command %q has invalid or duplicate flag %q", m.Name, command.Path, arg.Flag)
			}
			seenFlags[arg.Flag] = true
		}
		if arg.Type == "secret-file" && arg.Flag == "" {
			return fmt.Errorf("plugin %s operator command %q secret argument %q must be a flag", m.Name, command.Path, arg.Name)
		}
	}
	return nil
}

func (m Manifest) validateSettings() error {
	if m.Settings.Title == "" {
		return fmt.Errorf("plugin %s settings title is required", m.Name)
	}
	seenStatus := map[string]bool{}
	for _, status := range m.Settings.Status {
		if !ValidName(status.Name) || status.Label == "" || seenStatus[status.Name] {
			return fmt.Errorf("plugin %s has invalid or duplicate settings status %q", m.Name, status.Name)
		}
		seenStatus[status.Name] = true
	}
	seenFields := map[string]bool{}
	for _, section := range m.Settings.Sections {
		if err := m.validateSettingSection(section, seenFields); err != nil {
			return err
		}
	}
	return nil
}

// validateSettingSection checks one section. seenFields spans the sections,
// because every field of the settings form shares one namespace; an action may
// only name fields of its own section.
func (m Manifest) validateSettingSection(section SettingSection, seenFields map[string]bool) error {
	settingTypes := map[string]bool{"string": true, "password": true, "integer-list": true}
	if section.Title == "" {
		return fmt.Errorf("plugin %s settings section title is required", m.Name)
	}
	fields := map[string]bool{}
	for _, field := range section.Fields {
		if !ValidName(field.Name) || field.Label == "" || !settingTypes[field.Type] || seenFields[field.Name] {
			return fmt.Errorf("plugin %s has invalid or duplicate settings field %q", m.Name, field.Name)
		}
		seenFields[field.Name] = true
		fields[field.Name] = true
	}
	for _, action := range section.Actions {
		if action.Label == "" || !ValidName(action.Action) {
			return fmt.Errorf("plugin %s has invalid settings action %q", m.Name, action.Action)
		}
		for _, field := range action.Fields {
			if !fields[field] {
				return fmt.Errorf("plugin %s settings action %q references unknown field %q", m.Name, action.Action, field)
			}
		}
	}
	return nil
}

func (m Manifest) ValidateOperatorAction(action string, data map[string]any) error {
	types, required := map[string]string{}, map[string]bool{}
	declared := false
	for _, command := range m.OperatorCommands {
		if command.Action != action {
			continue
		}
		declared = true
		for _, arg := range command.Args {
			types[arg.Name] = arg.Type
			required[arg.Name] = required[arg.Name] || arg.Required
		}
	}
	for _, section := range settingsSections(m.Settings) {
		fieldTypes := map[string]string{}
		fieldRequired := map[string]bool{}
		for _, field := range section.Fields {
			fieldTypes[field.Name] = field.Type
			fieldRequired[field.Name] = field.Required
		}
		for _, button := range section.Actions {
			if button.Action != action {
				continue
			}
			declared = true
			for _, name := range button.Fields {
				types[name] = fieldTypes[name]
				required[name] = required[name] || fieldRequired[name]
			}
		}
	}
	if !declared {
		return nil
	}
	for name := range required {
		if required[name] {
			if _, ok := data[name]; !ok {
				return fmt.Errorf("plugin %s action %q requires field %q", m.Name, action, name)
			}
		}
	}
	for name, value := range data {
		if name == "action" {
			continue
		}
		typ, ok := types[name]
		if !ok {
			return fmt.Errorf("plugin %s action %q does not accept field %q", m.Name, action, name)
		}
		if !operatorValueMatches(typ, value) {
			return fmt.Errorf("plugin %s action %q field %q must be %s", m.Name, action, name, typ)
		}
	}
	return nil
}

func settingsSections(settings *SettingsContribution) []SettingSection {
	if settings == nil {
		return nil
	}
	return settings.Sections
}

func operatorValueMatches(typ string, value any) bool {
	switch typ {
	case "string", "secret-file", "password":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		return integerValue(value)
	case "integer-list":
		switch values := value.(type) {
		case []int64:
			return true
		case []int:
			return true
		case []any:
			for _, item := range values {
				if !integerValue(item) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func integerValue(value any) bool {
	switch value := value.(type) {
	case int, int32, int64:
		return true
	case float64:
		return value == float64(int64(value))
	case json.Number:
		_, err := value.Int64()
		return err == nil
	default:
		return false
	}
}

func (m Manifest) HasType(t string) bool {
	for _, x := range m.Types {
		if x == t {
			return true
		}
	}
	return false
}

// LoadPrompt returns the system-prompt fragment a plugin contributes, read from
// the file named by its manifest's `prompt` field. ok is false when the plugin
// declares no prompt. The manifest is validated first, so the path is guaranteed
// confined to the plugin dir.
func LoadPrompt(dir string) (body string, ok bool, err error) {
	m, err := LoadManifest(dir)
	if err != nil {
		return "", false, err
	}
	if m.Prompt == "" {
		return "", false, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.Clean(m.Prompt)))
	if err != nil {
		return "", false, fmt.Errorf("plugin %s prompt: %w", m.Name, err)
	}
	return string(b), true, nil
}

type ResolvedPlugin = plugincaps.ResolvedPlugin

// ResolveInstalled returns a resolver for validated installed plugin
// manifests. A promptless plugin is installed; a missing directory is not.
func ResolveInstalled(pluginsDir string) plugincaps.ExternalResolver {
	return resolveInstalled(pluginsDir, true)
}

// ResolveInstalledMetadata validates only active plugin capability metadata.
// Schema-v2 images name modules explicitly and never consume the manifest's
// legacy prompt field, so a missing legacy prompt file must not affect them.
func ResolveInstalledMetadata(pluginsDir string) plugincaps.ExternalResolver {
	return resolveInstalled(pluginsDir, false)
}

func ResolveEnabledInstalledMetadata(pluginsDir string, store *Store) plugincaps.ExternalResolver {
	metadata := ResolveInstalledMetadata(pluginsDir)
	return func(name string) (ResolvedPlugin, error) {
		resolved, err := metadata(name)
		if err != nil || !resolved.Installed || store == nil {
			return resolved, err
		}
		record, ok, err := store.Get(name)
		if err != nil {
			return ResolvedPlugin{}, err
		}
		active, activeOK, err := store.ActiveVersion(name)
		if err != nil {
			return ResolvedPlugin{}, err
		}
		if !ok || !record.Enabled || !activeOK || active != record.Version {
			return ResolvedPlugin{}, nil
		}
		return resolved, nil
	}
}

func resolveInstalled(pluginsDir string, loadPrompt bool) plugincaps.ExternalResolver {
	return func(name string) (ResolvedPlugin, error) {
		if !ValidName(name) {
			return ResolvedPlugin{}, fmt.Errorf("invalid plugin name %q", name)
		}
		nameDir := filepath.Join(pluginsDir, name)
		dir := nameDir
		if active, readErr := os.ReadFile(filepath.Join(nameDir, activeVersionFile)); readErr == nil {
			version := strings.TrimSpace(string(active))
			if version == "" || strings.ContainsAny(version, `/\\`) {
				return ResolvedPlugin{}, fmt.Errorf("plugin %s has invalid active version", name)
			}
			dir = filepath.Join(nameDir, version)
		}
		fi, statErr := os.Stat(dir)
		if os.IsNotExist(statErr) {
			return ResolvedPlugin{}, nil
		}
		if statErr != nil {
			return ResolvedPlugin{}, fmt.Errorf("plugin %s: %w", name, statErr)
		}
		if !fi.IsDir() {
			return ResolvedPlugin{}, fmt.Errorf("plugin %s path is not a directory", name)
		}
		manifest, err := LoadManifest(dir)
		if err != nil {
			return ResolvedPlugin{}, fmt.Errorf("plugin %s: %w", name, err)
		}
		if manifest.Name != name {
			return ResolvedPlugin{}, fmt.Errorf("plugin directory %q contains manifest for %q", name, manifest.Name)
		}
		resolved := ResolvedPlugin{Installed: true}
		if !loadPrompt || manifest.Prompt == "" {
			return resolved, nil
		}
		body, err := readConfinedPrompt(dir, manifest)
		if err != nil {
			return ResolvedPlugin{}, err
		}
		resolved.Prompt, resolved.HasPrompt = body, true
		return resolved, nil
	}
}

func readConfinedPrompt(dir string, manifest Manifest) (string, error) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("plugin %s directory: %w", manifest.Name, err)
	}
	promptPath, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.Clean(manifest.Prompt)))
	if err != nil {
		return "", fmt.Errorf("plugin %s prompt: %w", manifest.Name, err)
	}
	rel, err := filepath.Rel(realDir, promptPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("plugin %s prompt escapes the plugin dir", manifest.Name)
	}
	b, err := os.ReadFile(promptPath)
	if err != nil {
		return "", fmt.Errorf("plugin %s prompt: %w", manifest.Name, err)
	}
	return string(b), nil
}

const legacyManifestFile = "plugin.json"

// Compare exact bytes so an older reader cannot see a different declaration.
func manifestBytes(dir string) ([]byte, error) {
	var data []byte
	for _, name := range []string{"module.json", legacyManifestFile} {
		path := filepath.Join(dir, name)
		raw, _, err := safefs.ReadRegular(path, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		if data != nil && !bytes.Equal(data, raw) {
			return nil, fmt.Errorf("conflicting module manifests in %s", dir)
		}
		data = raw
	}
	if data == nil {
		return nil, fmt.Errorf("missing module manifest in %s: %w", dir, os.ErrNotExist)
	}
	return data, nil
}

func LoadManifest(dir string) (Manifest, error) {
	b, err := manifestBytes(dir)
	if err != nil {
		return Manifest{}, err
	}
	return validatedManifest(b)
}

func validatedManifest(b []byte) (Manifest, error) {
	m, err := ParseManifest(b)
	if err != nil {
		return Manifest{}, err
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}
