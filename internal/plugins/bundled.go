package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// BundledModulePrefix is the file name prefix of a module executable shipped
// beside the daemon; DiscoverBundled lists those files.
const BundledModulePrefix = "tariboy-module-"

// bundledManifestTimeout bounds `<exe> manifest` during discovery.
const bundledManifestTimeout = 2 * time.Second

// bundledManifestMax caps the manifest a module executable may print.
const bundledManifestMax = 1 << 20

// BundledModule is the source of a plugin shipped with tariboy: its executable
// beside the daemon and its manifest.
type BundledModule struct {
	Executable string
	Manifest   Manifest
}

// RegisterBundled remembers the bundled source of manifest.Name. A registered
// name is reserved against operator installs, and Enable of it reinstalls it
// from executable after the operator removed it.
func (h *Host) RegisterBundled(executable string, manifest Manifest) {
	h.bundledMu.Lock()
	defer h.bundledMu.Unlock()
	h.bundled[manifest.Name] = BundledModule{Executable: executable, Manifest: manifest}
}

func (h *Host) bundledSource(name string) (BundledModule, bool) {
	h.bundledMu.Lock()
	defer h.bundledMu.Unlock()
	src, ok := h.bundled[name]
	return src, ok
}

// EnsureBundled installs a trusted sibling binary through the ordinary plugin
// package path, as a bundled plugin. A missing binary is normal in `go run`
// developer builds. A name the operator removed (a tombstone) is skipped, a
// disabled record stays disabled (the files are installed, nothing starts),
// and each agent_bins exec is copied from beside executable into the version
// directory. It reports whether it installed.
func (h *Host) EnsureBundled(executable string, manifest Manifest) (bool, error) {
	return h.ensureBundled(executable, manifest, false)
}

// ensureBundled is EnsureBundled; enable installs a tombstoned name too and
// turns a disabled record on (plugin enable).
func (h *Host) ensureBundled(executable string, manifest Manifest, enable bool) (bool, error) {
	if !enable {
		tombstoned, err := h.cfg.Store.HasTombstone(manifest.Name)
		if err != nil || tombstoned {
			return false, err
		}
	}
	info, err := os.Stat(executable)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("bundled plugin executable is not a regular file")
	}
	if manifest.Exec == "" || filepath.Base(executable) != manifest.Exec {
		return false, fmt.Errorf("bundled plugin exec %q does not match %q", manifest.Exec, filepath.Base(executable))
	}
	if err := manifest.Validate(); err != nil {
		return false, err
	}
	staging, err := h.stageBundled(executable, manifest)
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(staging)
	opts := installOptions{bundled: true, enable: enable, sourcePath: filepath.Dir(executable)}
	if _, err := h.install(staging, opts); err != nil {
		return false, err
	}
	return true, nil
}

// stageBundled builds an installable package of a bundled plugin in a
// temporary directory under PluginsDir: plugin.json, the executable and the
// agent bins beside it.
func (h *Host) stageBundled(executable string, manifest Manifest) (string, error) {
	if err := os.MkdirAll(h.cfg.PluginsDir, 0o700); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(h.cfg.PluginsDir, ".bundled-")
	if err != nil {
		return "", err
	}
	if err := fillBundledStaging(staging, executable, manifest); err != nil {
		os.RemoveAll(staging)
		return "", err
	}
	return staging, nil
}

func fillBundledStaging(staging, executable string, manifest Manifest) error {
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, "plugin.json"), encoded, 0o600); err != nil {
		return err
	}
	if err := copyBundledExecutable(executable, filepath.Join(staging, manifest.Exec)); err != nil {
		return err
	}
	for _, bin := range manifest.AgentBins {
		target := filepath.Join(staging, bin.Exec)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := copyBundledExecutable(filepath.Join(filepath.Dir(executable), bin.Exec), target); err != nil {
			return fmt.Errorf("bundled module %s agent bin %s: %w", manifest.Name, bin.Name, err)
		}
	}
	return nil
}

func copyBundledExecutable(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// DiscoverBundled lists the module executables shipped in dir: regular
// executable files named tariboy-module-*. It runs `<exe> manifest` on each
// with a 2 s timeout and the environment plugin processes get (provider keys
// scrubbed), parses and validates the printed manifest as a bundled one, and
// returns the modules that pass. A failing executable is logged and skipped;
// a missing dir yields none.
func DiscoverBundled(ctx context.Context, dir string, log *slog.Logger) []BundledModule {
	if log == nil {
		log = slog.Default()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Warn("list bundled modules", "dir", dir, "err", err)
		}
		return nil
	}
	var out []BundledModule
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), BundledModulePrefix) || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		m, err := readBundledManifest(ctx, path)
		if err != nil {
			log.Warn("bundled module skipped", "executable", path, "err", err)
			continue
		}
		out = append(out, BundledModule{Executable: path, Manifest: m})
	}
	return out
}

// readBundledManifest runs `<path> manifest` and returns the validated
// manifest it prints.
func readBundledManifest(ctx context.Context, path string) (Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, bundledManifestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "manifest")
	cmd.Env = scrubProviderKeys(os.Environ())
	cmd.Dir = filepath.Dir(path)
	// Own process group, killed whole on timeout, so a child that holds
	// stdout cannot keep Wait blocked.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var stdout limitedBuffer
	stdout.max = bundledManifestMax
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return Manifest{}, fmt.Errorf("%s manifest: %w", filepath.Base(path), err)
	}
	if stdout.overflow {
		return Manifest{}, fmt.Errorf("%s manifest: output exceeds %d bytes", filepath.Base(path), bundledManifestMax)
	}
	m, err := ParseManifest(stdout.buf.Bytes())
	if err != nil {
		return Manifest{}, err
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	if err := CheckPermissions(m, true); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// limitedBuffer keeps at most max bytes and notes an overflow.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	room := b.max - b.buf.Len()
	if n > room {
		b.overflow = true
		p = p[:max(room, 0)]
	}
	b.buf.Write(p)
	return n, nil
}
