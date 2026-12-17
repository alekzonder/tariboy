package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/internal/release"
)

// processes returns the versions in use by any program, and the managed
// daemon PIDs. A failed scan blocks activation and disables pruning.
func processes(root string, all bool) (map[string]bool, map[int]string, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	daemons := map[int]string{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		path, err := os.Readlink(filepath.Join(dir, "exe"))
		if os.IsNotExist(err) {
			continue
		}
		if os.IsPermission(err) {
			// Some unrelated system services hide exe even from the same user.
			comm, e := os.ReadFile(filepath.Join(dir, "comm"))
			name := strings.TrimSuffix(string(comm), "\n")
			if os.IsNotExist(e) || e == nil && name != "tariboyd" && (!all || !slices.Contains(release.Programs[:], name)) {
				continue
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("cannot inspect PID %d: %w", pid, err)
		}
		rel, ok := strings.CutPrefix(path, root+"/")
		if !ok {
			continue
		}
		v, _, _ := strings.Cut(rel, "/")
		used[v] = true
		if filepath.Base(strings.TrimSuffix(path, " (deleted)")) == "tariboyd" {
			daemons[pid] = path
		}
	}
	return used, daemons, nil
}

func running(ctx context.Context, d Daemon, root, v string) (bool, error) {
	pid, version, err := d.Status(ctx)
	if err != nil {
		return false, err
	}
	_, daemons, err := processes(root, false)
	if err != nil {
		return false, err
	}
	if pid == 0 && version == "" && len(daemons) == 0 {
		return false, nil
	}
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false, err
	}
	if pid <= 0 || version != v || len(daemons) != 1 || daemons[pid] != filepath.Join(dir, v, "tariboyd") {
		return false, fmt.Errorf("check and stop conflicting instances manually: selected PID %d version %q, managed daemons %v", pid, version, daemons)
	}
	return true, nil
}

func fingerprint(d Daemon) string {
	if f, ok := d.(interface{ Fingerprint() string }); ok {
		return f.Fingerprint()
	}
	return ""
}

func start(ctx context.Context, d Daemon, root, v string) error {
	if err := d.Start(ctx, filepath.Join(root, v, "tariboyd")); err != nil {
		return err
	}
	ok, err := running(ctx, d, root, v)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("daemon %s did not start", v)
	}
	return nil
}

func stop(ctx context.Context, d Daemon, root, v string) error {
	if err := d.Stop(ctx); err != nil {
		return err
	}
	// RPC shutdown can complete just before the process exits.
	deadline := time.Now().Add(2 * time.Second)
	for {
		ok, err := running(ctx, d, root, v)
		if !ok && err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return err
			}
			return fmt.Errorf("daemon %s is still running", v)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
