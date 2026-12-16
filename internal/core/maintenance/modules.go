package maintenance

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ModuleSnapshotter writes a consistent copy of the modules' data during the
// nightly backup (the data.snapshot hook). The daemon implements it over its
// module host (internal/core/daemon).
type ModuleSnapshotter interface {
	// SnapshotModules lists, by name, the installed and enabled modules that
	// declare data.snapshot.
	SnapshotModules() []string
	// Snapshot asks module to write its copy into dir, an absolute directory
	// the core created. A module that is not running gives an error.
	Snapshot(module, dir string) error
}

// moduleSnapshotsDir is <backups>/modules, the only directory module
// snapshots are written to and pruned from.
func (s *Service) moduleSnapshotsDir() string { return filepath.Join(s.backupDir, "modules") }

// snapshotModules runs after the core copy succeeded: each module writes into
// <backups>/modules/<name>-<stamp>/, then its old snapshots are pruned to
// keep. A failure is a warning naming the module and never fails the run.
func (s *Service) snapshotModules(keep int, stamp string) {
	if s.Modules == nil {
		return
	}
	modules := s.Modules.SnapshotModules()
	if len(modules) == 0 {
		return
	}
	root, err := filepath.Abs(s.moduleSnapshotsDir())
	if err == nil {
		err = os.MkdirAll(root, 0o700)
	}
	if err == nil {
		err = os.Chmod(root, 0o700)
	}
	if err != nil {
		s.log.Warn("module snapshots skipped", "dir", root, "err", err)
		return
	}
	for _, module := range modules {
		if !validSnapshotModule(module) {
			s.log.Warn("module snapshot skipped: invalid module name", "module", module)
			continue
		}
		s.snapshotModule(root, module, stamp)
		if err := pruneModuleSnapshots(root, module, keep); err != nil {
			s.log.Warn("prune module snapshots", "module", module, "err", err)
		}
	}
}

// snapshotModule creates the module's directory of this run and calls the
// hook; the directory of a failed snapshot is removed, as a partial copy is
// never a valid one.
func (s *Service) snapshotModule(root, module, stamp string) {
	dir := filepath.Join(root, module+"-"+stamp)
	// Mkdir, not MkdirAll: a directory that exists is not this run's and is
	// left alone.
	if err := os.Mkdir(dir, 0o700); err != nil {
		s.log.Warn("module snapshot failed", "module", module, "dir", dir, "err", err)
		return
	}
	if err := s.Modules.Snapshot(module, dir); err != nil {
		s.log.Warn("module snapshot failed", "module", module, "dir", dir, "err", err)
		if rerr := os.RemoveAll(dir); rerr != nil {
			s.log.Warn("remove failed module snapshot", "module", module, "dir", dir, "err", rerr)
		}
	}
}

// validSnapshotModule accepts a module name (modulehost.ValidName), so a module
// directory name never leaves the snapshots directory.
func validSnapshotModule(name string) bool {
	if name == "" || name[0] == '-' || name[0] == '_' {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// pruneModuleSnapshots keeps the newest keep snapshot directories of module
// in root. Only a directory named exactly <module>-<stamp> counts, so the
// snapshots of a module whose name starts with <module>- and an operator's
// own copies are never touched.
func pruneModuleSnapshots(root, module string, keep int) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var own []string
	for _, e := range entries {
		stamp, ok := strings.CutPrefix(e.Name(), module+"-")
		if !ok || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if t, err := time.Parse(backupStamp, stamp); err != nil || t.Format(backupStamp) != stamp {
			continue
		}
		own = append(own, e.Name())
	}
	sort.Strings(own) // UTC stamps sort chronologically
	for _, old := range own[:max(0, len(own)-keep)] {
		if err := os.RemoveAll(filepath.Join(root, old)); err != nil {
			return err
		}
	}
	return nil
}
