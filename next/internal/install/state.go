package install

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/release"
)

func paths() (root, bin string, err error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", "", fmt.Errorf("installer requires an absolute HOME")
	}
	return filepath.Join(home, ".local/lib/tariboy"), filepath.Join(home, ".local/bin"), nil
}

// Lock serializes daemon control and updates, even before the first installation.
func Lock() (func(), error) {
	root, _, err := paths()
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(root)
	if err = os.MkdirAll(parent, 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(parent, ".tariboy.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	return exclusive(f, "another installation or daemon command is active")
}

// LockDaemon holds one lock across all releases of a managed installation.
func LockDaemon() (func(), error) {
	if runtime.GOOS != "linux" {
		return func() {}, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return lockDaemon(executable)
}

func lockDaemon(executable string) (func(), error) {
	path, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(filepath.Dir(path))
	if _, err := os.Lstat(filepath.Join(root, stateName)); os.IsNotExist(err) {
		return func() {}, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	return exclusive(f, "another daemon is running from this installation")
}

func exclusive(f *os.File, message string) (func(), error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", message, err)
	}
	return func() { f.Close() }, nil
}

// History is most recent successful activation first. Checks includes
// verified candidates that failed to start, so they can be retried safely.
type state struct {
	History      []string
	BuildHistory []string `json:",omitempty"`
	Checks       map[string]string
	Pending      *transaction
}

type transaction struct {
	Target      string
	Running     bool
	Fingerprint string
}

const stateName = "next-install.json"

var gitRevision = regexp.MustCompile(`^[a-f0-9]{40}$`)

func baseVersion(v string) string {
	base, _, _ := strings.Cut(v, "+g")
	return base
}

func validBuild(v string) bool {
	base, rev, source := strings.Cut(v, "+g")
	return release.Valid(base) && (!source || gitRevision.MatchString(rev))
}

func load(root string) (state, error) {
	var s state
	path := filepath.Join(root, stateName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return s, fmt.Errorf("unmanaged installation at %s", root)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if len(s.History) == 0 {
		return s, fmt.Errorf("empty history in %s", path)
	}
	if len(s.BuildHistory) > 0 {
		if s.BuildHistory[0] != s.History[0] {
			return s, fmt.Errorf("inconsistent build history in %s", path)
		}
		s.History, s.BuildHistory = s.BuildHistory, nil
	}
	for _, v := range s.History {
		if !validBuild(v) || s.Checks[v] == "" {
			return s, fmt.Errorf("invalid history in %s", path)
		}
	}
	if p := s.Pending; p != nil && (!validBuild(p.Target) || s.Checks[p.Target] == "") {
		return s, fmt.Errorf("invalid transaction in %s", path)
	}
	return s, nil
}

func (s state) save(root string) error {
	f, err := os.CreateTemp(root, ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// Older release CLIs reject nonnumeric history after a rollback.
	if len(s.History) > 0 && release.Valid(s.History[0]) {
		releases := slices.DeleteFunc(slices.Clone(s.History), func(v string) bool { return !release.Valid(v) })
		if len(releases) != len(s.History) {
			s.BuildHistory, s.History = s.History, releases
		}
	}
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(root, stateName))
}

// Length prefixes prevent a change to the boundary between two programs
// from preserving the checksum of the set.
func digest(dir string) (string, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("unexpected payload path %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) != len(release.Programs) {
		return "", fmt.Errorf("unexpected contents in %s", dir)
	}
	h := sha256.New()
	for _, name := range release.Programs {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return "", fmt.Errorf("invalid program %s", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s %d\n", name, info.Size())
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (s state) verify(root, v string) error {
	dir := filepath.Join(root, v)
	sum, err := digest(dir)
	if err != nil {
		return err
	}
	if sum != s.Checks[v] {
		return fmt.Errorf("installation changed at %s", dir)
	}
	return nil
}

func checkLinks(root, bin string, initial, repair bool) error {
	for _, name := range release.Programs {
		path := filepath.Join(bin, name)
		want := filepath.Join(root, "current", name)
		got, err := os.Readlink(path)
		if os.IsNotExist(err) && initial {
			if repair {
				if err = os.Symlink(want, path); err != nil {
					return err
				}
			}
			continue
		}
		if err != nil || got != want || initial && !repair {
			return fmt.Errorf("refusing to replace missing or foreign command %s", path)
		}
	}
	return nil
}

func (s state) current(root string) (string, error) {
	path := filepath.Join(root, "current")
	v, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	if v != s.History[0] && (s.Pending == nil || s.Pending.Target != v) {
		return "", fmt.Errorf("foreign link %s -> %s", path, v)
	}
	return v, nil
}

func point(root, expected, v string) error {
	dir, err := os.MkdirTemp(root, ".switch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	link := filepath.Join(dir, "current")
	if err = os.Symlink(v, link); err != nil {
		return err
	}
	current := filepath.Join(root, "current")
	got, err := os.Readlink(current)
	if err != nil {
		return err
	}
	if got != expected {
		return fmt.Errorf("refusing to replace changed link %s -> %s", current, got)
	}
	return os.Rename(link, current)
}

func removeIdle(dir string) (bool, error) {
	// Keep every probe open so no program can start during deletion.
	for _, name := range release.Programs {
		f, err := openIdle(filepath.Join(dir, name))
		if err != nil {
			return false, nil
		}
		defer f.Close()
	}
	// An interruption must never leave a partially deleted release in place.
	trash, err := os.MkdirTemp(filepath.Dir(dir), ".remove-")
	if err != nil {
		return false, err
	}
	defer os.Remove(trash)
	dest := filepath.Join(trash, filepath.Base(dir))
	if err := os.Rename(dir, dest); err != nil {
		return false, err
	}
	for _, name := range release.Programs {
		if err := os.Remove(filepath.Join(dest, name)); err != nil {
			return false, err
		}
	}
	return true, os.Remove(dest)
}

func (s state) cleanup(root string, keep int, helpers []string) error {
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	var pinned []string
	for _, helper := range helpers {
		path, err := filepath.EvalSymlinks(helper)
		if err != nil {
			return err
		}
		if filepath.Dir(filepath.Dir(path)) == dir {
			pinned = append(pinned, filepath.Base(filepath.Dir(path)))
		}
	}
	if keep == 0 {
		keep = 5
	}
	keep = max(2, keep)
	for v := range s.Checks {
		if !validBuild(v) || slices.Contains(pinned, v) || slices.Contains(s.History[:min(keep, len(s.History))], v) {
			continue
		}
		if s.verify(root, v) != nil {
			continue
		}
		removed, err := removeIdle(filepath.Join(root, v))
		if err != nil {
			return err
		}
		if !removed {
			continue
		}
		delete(s.Checks, v)
		s.History = slices.DeleteFunc(s.History, func(item string) bool { return item == v })
	}
	return s.save(root)
}
