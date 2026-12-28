package paths

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const storageFormat = "2"

// EnsureFormat checks the shared storage root before any other data is written.
// Only a missing or empty directory can receive an initial VERSION.
func EnsureFormat(base string) error {
	if base == "" {
		return errors.New("empty storage path")
	}
	base = filepath.Clean(base)
	if err := checkFormat(base); err != nil {
		if errors.Is(err, os.ErrPermission) {
			err = fmt.Errorf("check storage permissions: %w", err)
		}
		return fmt.Errorf("storage %s requires format %s: %w", base, storageFormat, err)
	}
	return nil
}

func checkFormat(base string) error {
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	dir, err := os.Open(base)
	if err != nil {
		return err
	}
	defer dir.Close()
	// Lock the directory itself so a lock file cannot invalidate an empty root.
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX); err != nil {
		return fmt.Errorf("lock storage: %w", err)
	}
	marker := filepath.Join(base, "VERSION")
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := dir.Readdirnames(1); errors.Is(err, io.EOF) {
			return publishFormat(base, marker)
		} else if err != nil {
			return err
		}
		return errors.New("missing VERSION in nonempty directory, stop all storage users, back up important data and manually remove the old directory before initializing. Removal destroys local images, mail, agents and modules")
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("invalid VERSION: expected a regular file, symlinks are forbidden")
	}
	if err := readFormat(marker); err != nil {
		return err
	}
	if err := CheckImagesDir(Home(base).ImagesDir()); err != nil {
		return fmt.Errorf("found format %s but %w", storageFormat, err)
	}
	return nil
}

// CheckImagesDir rejects redirected stores even if the directory changed after startup.
func CheckImagesDir(dir string) error {
	images, err := os.Lstat(filepath.Clean(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !images.IsDir() {
		return fmt.Errorf("images must be a directory, symlinks are forbidden: %s", dir)
	}
	return nil
}

func readFormat(marker string) error {
	f, err := os.OpenFile(marker, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 22))
	if err != nil {
		return err
	}
	if string(data) == storageFormat+"\n" {
		return nil
	}
	n, err := strconv.ParseUint(strings.TrimSuffix(string(data), "\n"), 10, 64)
	if err != nil || strconv.FormatUint(n, 10)+"\n" != string(data) {
		return errors.New("invalid VERSION: expected a decimal format number followed by a newline")
	}
	return fmt.Errorf("found format %d, use a compatible program version", n)
}

func publishFormat(base, marker string) error {
	f, err := os.CreateTemp(base, ".VERSION-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(storageFormat + "\n")
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Publish complete bytes without replacing an existing marker.
	return os.Link(f.Name(), marker)
}
