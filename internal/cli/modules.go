package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LoadModuleCommands registers the commands and groups of the installed
// protocol 2 modules under modulesDir, as the daemon's gateway registers
// them, so help and dispatch know them without asking the daemon. A module
// counts when its directory names an active version (the active-version
// file) and has no disabled marker; a protocol 1 module contributes its
// commands through the daemon instead (LoadContributions). A command runs
// over the normal transport: the daemon serves it while the module runs.
//
// Skip modules already registered by the CLI so their local behavior stays
// available even before their first installation.
// An empty or missing modulesDir registers nothing. A module that cannot be
// read or whose commands clash with registered ones is skipped and its
// error joined into the result; the other modules still load.
func LoadModuleCommands(reg *Registry, modulesDir string, registered ...string) error {
	if modulesDir == "" {
		return nil
	}
	entries, err := os.ReadDir(modulesDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read modules directory: %w", err)
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !modulemanifest.ValidName(e.Name()) || slices.Contains(registered, e.Name()) {
			continue
		}
		m, ok, err := installedModule(filepath.Join(modulesDir, e.Name()))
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
func installedModule(dir string) (modulemanifest.Manifest, bool, error) {
	if _, err := os.Stat(filepath.Join(dir, modulemanifest.DisabledMarkerFile)); err == nil {
		return modulemanifest.Manifest{}, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, modulemanifest.ActiveVersionFile))
	if errors.Is(err, os.ErrNotExist) {
		return modulemanifest.Manifest{}, false, nil
	}
	if err != nil {
		return modulemanifest.Manifest{}, false, err
	}
	version := strings.TrimSpace(string(raw))
	if version == "" || strings.ContainsAny(version, `/\`) || version == "." || version == ".." {
		return modulemanifest.Manifest{}, false, fmt.Errorf("invalid active version %q", version)
	}
	m, err := modulemanifest.Load[struct{}](filepath.Join(dir, version))
	if err != nil {
		return modulemanifest.Manifest{}, false, err
	}
	if m.Name != filepath.Base(dir) {
		return modulemanifest.Manifest{}, false, fmt.Errorf("directory contains the manifest of %q", m.Name)
	}
	return m, m.ProtocolVersion == modproto.ProtocolV2, nil
}

// RegisterModule registers the groups and commands of m, all or nothing.
// The CLI can supply a decorator when registering a module locally.
func RegisterModule(reg *Registry, m modulemanifest.Manifest, decorate func(*Command)) error {
	cmds, groups, err := modulemanifest.RegistryCommands(m.Name, m.API, requiresHTTP)
	if err != nil {
		return err
	}
	return registerCommands(reg, groups, cmds, decorate)
}

func registerCommands(reg *Registry, groups []registry.Group, cmds []Command, decorate func(*Command)) error {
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
		if _, exists := reg.Group(c.Path); exists {
			undo()
			return fmt.Errorf("command %s collides with group", c.Path)
		}
		if err := reg.Register(c); err != nil {
			undo()
			return err
		}
		doneCmds = append(doneCmds, c.Path)
	}
	return nil
}

// HTTP handlers run on the daemon.
func requiresHTTP(*Ctx, registry.Request) (any, error) {
	return nil, errors.New("command requires HTTP")
}
