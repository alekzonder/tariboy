package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/plugincaps"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const ProtocolVersion = modulemanifest.ProtocolVersion
const legacyManifestFile = modulemanifest.LegacyManifestFile
const activeVersionFile = modulemanifest.ActiveVersionFile
const logsDirName = modulemanifest.LogsDirName
const workdirName = modulemanifest.WorkdirName
const socketFileName = modulemanifest.SocketFileName
const disabledMarkerFile = modulemanifest.DisabledMarkerFile
const embeddedDirName = modulemanifest.EmbeddedDirName

type MailCaps = modulemanifest.MailCaps
type OperatorCommand = modulemanifest.OperatorCommand
type OperatorArg = modulemanifest.OperatorArg
type SettingsContribution = modulemanifest.SettingsContribution
type SettingStatus = modulemanifest.SettingStatus
type SettingSection = modulemanifest.SettingSection
type SettingField = modulemanifest.SettingField
type SettingAction = modulemanifest.SettingAction
type Contribution = modulemanifest.Contribution

type Manifest = modulemanifest.Declaration[hostState]
type hostState struct {
	// UIActive is set only for a process with a verified operator grant.
	UIActive func() bool `json:"-"`

	// ServiceLife closes when the serving process loses its token. Only the host sets it.
	ServiceLife    <-chan struct{} `json:"-"`
	TrustedService bool            `json:"-"`

	// OperatorDeadlines is set by the host for exact METHOD /path patterns.
	OperatorDeadlines map[string]modproto.OperatorDeadline `json:"-"`
	pinnedProvider    string
}

// Pinned reports whether the host supplied the declaration for this owner.
func (s hostState) Pinned(name string, protocol int) bool {
	return s.pinnedProvider != "" && s.pinnedProvider == name && protocol == modproto.ProtocolV2
}

func ValidName(name string) bool                   { return modulemanifest.ValidName(name) }
func reservedDirName(name string) bool             { return modulemanifest.ReservedDirName(name) }
func ParseManifest(b []byte) (Manifest, error)     { return modulemanifest.Parse[hostState](b) }
func manifestBytes(dir string) ([]byte, error)     { return modulemanifest.Bytes(dir) }
func LoadManifest(dir string) (Manifest, error)    { return modulemanifest.Load[hostState](dir) }
func validatedManifest(b []byte) (Manifest, error) { return modulemanifest.Validated[hostState](b) }

// ManifestOf reads a module's manifest as the host reads a package manifest: through
// JSON and ParseManifest. A module the daemon serves in its own process has no
// manifest file. The daemon reads its manifest from code this way.
func ManifestOf(m modproto.Manifest) (Manifest, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(raw)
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
