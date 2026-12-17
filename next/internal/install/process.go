package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/internal/release"
)

// Linux refuses a writable open of a running executable (ETXTBSY), even
// when /proc hides its path. Never write to or truncate the file.
func openIdle(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("unexpected program %s", path)
	}
	return os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func processes(root string) (map[int]string, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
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
			return nil, err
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
			continue // running checks installed daemon files separately.
		}
		if err != nil {
			return nil, fmt.Errorf("cannot inspect PID %d: %w", pid, err)
		}
		if !strings.HasPrefix(path, root+"/") {
			continue
		}
		if filepath.Base(strings.TrimSuffix(path, " (deleted)")) == "tariboyd" {
			daemons[pid] = path
		}
	}
	return daemons, nil
}

func (s state) running(ctx context.Context, d Daemon, root, v string) (bool, error) {
	pid, version, err := d.Status(ctx)
	if err != nil {
		return false, err
	}
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false, err
	}
	daemons, err := processes(dir)
	if err != nil {
		return false, err
	}
	// A second instance of the same executable remains busy after Stop.
	for version := range s.Checks {
		if !release.Valid(version) || (pid > 0 && version == v) {
			continue
		}
		path := filepath.Join(dir, version)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() {
			return false, fmt.Errorf("cannot inspect installation %s", path)
		}
		f, err := openIdle(filepath.Join(path, "tariboyd"))
		if err != nil {
			return false, fmt.Errorf("check and stop conflicting instances manually: %w", err)
		}
		if err := f.Close(); err != nil {
			return false, err
		}
	}
	if pid == 0 && version == "" && len(daemons) == 0 {
		return false, nil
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

func (s state) start(ctx context.Context, d Daemon, root, v string) error {
	if err := d.Start(ctx, filepath.Join(root, v, "tariboyd")); err != nil {
		return err
	}
	ok, err := s.running(ctx, d, root, v)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("daemon %s did not start", v)
	}
	return nil
}

func (s state) stop(ctx context.Context, d Daemon, root, v string) error {
	if err := d.Stop(ctx); err != nil {
		return err
	}
	// RPC shutdown can complete just before the process exits.
	deadline := time.Now().Add(2 * time.Second)
	for {
		ok, err := s.running(ctx, d, root, v)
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
