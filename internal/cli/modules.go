package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LoadModuleCommands registers the commands and groups of the installed
// protocol 2 modules under pluginsDir, as the daemon's gateway registers
// them, so help and dispatch know them without asking the daemon. A module
// counts when its directory names an active version (the active-version
// file) and has no disabled marker; a protocol 1 plugin contributes its
// commands through the daemon instead (LoadPluginCommands). A command runs
// over the normal transport: the daemon serves it while the module runs.
//
// Skip modules already registered by the CLI so their local behavior stays
// available even before their first installation.
// An empty or missing pluginsDir registers nothing. A module that cannot be
// read or whose commands clash with registered ones is skipped and its
// error joined into the result; the other modules still load.
func LoadModuleCommands(reg *dispatch.Registry, pluginsDir string, registered ...string) error {
	if pluginsDir == "" {
		return nil
	}
	entries, err := os.ReadDir(pluginsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read plugins directory: %w", err)
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !plugins.ValidName(e.Name()) || slices.Contains(registered, e.Name()) {
			continue
		}
		m, ok, err := installedModule(filepath.Join(pluginsDir, e.Name()))
		if err == nil && ok {
			err = RegisterModule(reg, m, nil)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("module %s: %w", e.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// installedModule reads the manifest of the active version in dir. ok is
// false when dir holds no active, enabled protocol 2 module.
func installedModule(dir string) (plugins.Manifest, bool, error) {
	if _, err := os.Stat(filepath.Join(dir, "disabled")); err == nil {
		return plugins.Manifest{}, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "active-version"))
	if errors.Is(err, os.ErrNotExist) {
		return plugins.Manifest{}, false, nil
	}
	if err != nil {
		return plugins.Manifest{}, false, err
	}
	version := strings.TrimSpace(string(raw))
	if version == "" || strings.ContainsAny(version, `/\`) || version == "." || version == ".." {
		return plugins.Manifest{}, false, fmt.Errorf("invalid active version %q", version)
	}
	m, err := plugins.LoadManifest(filepath.Join(dir, version))
	if err != nil {
		return plugins.Manifest{}, false, err
	}
	if m.Name != filepath.Base(dir) {
		return plugins.Manifest{}, false, fmt.Errorf("directory contains the manifest of %q", m.Name)
	}
	return m, m.ProtocolVersion == modproto.ProtocolV2, nil
}

// RegisterModule registers the groups and commands of m, all or nothing.
// The CLI can supply a decorator when registering a module locally.
func RegisterModule(reg *dispatch.Registry, m plugins.Manifest, decorate func(*dispatch.Command)) error {
	cmds, groups, err := gateway.RegistryCommands(m)
	if err != nil {
		return err
	}
	var doneGroups, doneCmds []string
	undo := func() {
		for _, p := range doneCmds {
			reg.Unregister(p)
		}
		for _, p := range doneGroups {
			reg.UnregisterGroup(p)
		}
	}
	for _, g := range groups {
		if err := reg.RegisterGroup(g.Path, g.Summary); err != nil {
			undo()
			return err
		}
		doneGroups = append(doneGroups, g.Path)
	}
	for _, c := range cmds {
		if decorate != nil {
			decorate(&c)
		}
		if err := reg.Register(c); err != nil {
			undo()
			return err
		}
		doneCmds = append(doneCmds, c.Path)
	}
	return nil
}
