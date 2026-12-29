package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

func validHelper(value string) bool {
	return value == "" || filepath.IsAbs(value) || value == filepath.Base(value) && value != "." && value != ".."
}

// Helper prefers siblings for the packaged distribution. Explicit names
// are resolved using PATH, as in the embedded API.
func Helper(value, name string) (string, error) {
	if value != "" {
		if !validHelper(value) {
			return "", fmt.Errorf("%s must be an absolute path or command", name)
		}
		return exec.LookPath(value)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	sibling := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Lstat(sibling); !errors.Is(err, os.ErrNotExist) {
		return exec.LookPath(sibling)
	}
	return exec.LookPath(name)
}

func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("expected a private directory owned by the current user at %s", dir)
	}
	return nil
}

// OpenLog preflights the private daemon file before stopping a running instance.
func OpenLog(c Config) (*os.File, error) {
	if err := paths.EnsureFormat(c.BaseDir); err != nil {
		return nil, err
	}
	if err := PrivateDir(filepath.Dir(c.Log())); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(c.Log(), os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		f.Close()
		return nil, errors.New("expected a private regular log file")
	}
	return f, nil
}

// ReadToken validates the file at each use, including after atomic replacement.
func ReadToken(path string) (string, error) {
	return readToken(path, false)
}

func readToken(path string, strict bool) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("token requires a private regular file")
	}
	if strict && (info.Mode().Perm() != 0600 || info.Sys().(*syscall.Stat_t).Nlink != 1) {
		return "", errors.New("expected a 0600 token file without links")
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if len(b) > 4096 || v == "" || strings.IndexFunc(v, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("invalid token file")
	}
	return v, nil
}
