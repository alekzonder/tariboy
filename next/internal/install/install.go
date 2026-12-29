// Package install activates verified Linux releases under the operator's HOME.
package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/next/internal/release"
)

type Request struct {
	Version, Directory  string
	Rollback, Cleanup   bool
	Keep                int
	Helpers             []string
	SourceDir, Instance string
	Backup              func() error
}

// Daemon reports (0, "", nil) only for a known stopped instance.
type Daemon interface {
	Status(context.Context) (int, string, error)
	Stop(context.Context) error
	Start(context.Context, string) error
}

// Apply requires Lock. A local Directory is only accepted for first install.
func Apply(ctx context.Context, r Request, d Daemon) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("release installation requires Linux")
	}
	root, bin, err := paths()
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		if r.Directory == "" || r.SourceDir != "" {
			return "", errors.New("no installation, run install.sh first")
		}
		return bootstrap(ctx, r, root, bin)
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("unmanaged installation at %s", root)
	}
	s, err := load(root)
	if err != nil {
		return "", err
	}
	if s.Pending != nil {
		if err = s.recover(ctx, d, root, bin); err != nil {
			return "", err
		}
	}
	if r.Directory != "" {
		return "", errors.New("already installed, use tariboy update")
	}
	if err = checkLinks(root, bin, false, false); err != nil {
		return "", err
	}
	current, err := s.current(root)
	if err != nil {
		return "", err
	}
	target, err := s.selectVersion(ctx, r)
	if err != nil {
		return "", err
	}
	if err = s.verify(root, current); err != nil {
		return "", err
	}
	if current != target || r.SourceDir != "" {
		if r.SourceDir != "" {
			err = s.prepareBuild(root, target, r.SourceDir)
		} else {
			err = s.prepare(ctx, root, target, "")
		}
		if err != nil {
			return "", err
		}
		if err = s.activate(ctx, d, root, bin, target, r.Backup); err != nil {
			return "", err
		}
	}
	if r.Cleanup {
		if _, err = s.running(ctx, d, root, target); err != nil {
			return target, err
		}
		if err = s.cleanup(root, r.Keep, r.Helpers); err != nil {
			return target, fmt.Errorf("activated %s but cleanup failed: %w", target, err)
		}
	}
	return target, nil
}

func (s state) selectVersion(ctx context.Context, r Request) (string, error) {
	if r.Rollback {
		if len(s.History) < 2 {
			return "", errors.New("no previous release")
		}
		return s.History[1], nil
	}
	v := r.Version
	if r.SourceDir != "" {
		if !validBuild(v) || baseVersion(v) == v || release.Compare(baseVersion(v), baseVersion(s.History[0])) < 0 || r.Backup == nil {
			return "", errors.New("invalid or older source build")
		}
		return v, nil
	}
	if v == "" {
		var err error
		v, err = release.Latest(ctx)
		if err != nil {
			return "", err
		}
	}
	if !release.Valid(v) {
		return "", fmt.Errorf("invalid release %q", v)
	}
	if release.Compare(v, baseVersion(s.History[0])) < 0 {
		return "", errors.New("use tariboy rollback to downgrade")
	}
	return v, nil
}

func bootstrap(ctx context.Context, r Request, root, bin string) (string, error) {
	if !release.Valid(r.Version) {
		return "", fmt.Errorf("invalid release %q", r.Version)
	}
	if err := checkLinks(root, bin, true, false); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(filepath.Dir(root), ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	s := state{History: []string{r.Version}, Checks: map[string]string{}, Pending: &transaction{Target: r.Version}}
	if err = s.prepare(ctx, dir, r.Version, r.Directory); err != nil {
		return "", err
	}
	if err = os.Symlink(r.Version, filepath.Join(dir, "current")); err != nil {
		return "", err
	}
	if err = os.MkdirAll(bin, 0755); err != nil {
		return "", err
	}
	if err = os.Rename(dir, root); err != nil {
		return "", err
	}
	if err = s.recover(ctx, nil, root, bin); err != nil {
		return "", err
	}
	return r.Version, nil
}

func (s state) prepare(ctx context.Context, root, v, source string) error {
	path := filepath.Join(root, v)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return s.verify(root, v)
	}
	if slices.Contains(s.History, v) && source == "" {
		return fmt.Errorf("missing installed release %s", path)
	}
	dir, err := os.MkdirTemp(root, ".prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if source == "" {
		source = dir
		if err = release.Download(ctx, v, dir); err != nil {
			return err
		}
	}
	payload := filepath.Join(dir, "payload")
	if err = os.Mkdir(payload, 0700); err != nil {
		return err
	}
	if err = release.Extract(v, source, payload); err != nil {
		return err
	}
	s.Checks[v], err = digest(payload)
	if err != nil {
		return err
	}
	// Publish ownership first so an interruption never leaves an untracked payload.
	if err = s.save(root); err != nil {
		return err
	}
	return os.Rename(payload, path)
}

func compatible(ctx context.Context, d Daemon, root, v string) error {
	if guard, ok := d.(interface {
		Compatible(context.Context, string) error
	}); ok {
		return guard.Compatible(ctx, filepath.Join(root, v, "tariboyd"))
	}
	return nil
}

func (s *state) activate(ctx context.Context, d Daemon, root, bin, v string, backup func() error) error {
	old := s.History[0]
	if err := compatible(ctx, d, root, v); err != nil {
		return err
	}
	if err := compatible(ctx, d, root, old); err != nil {
		return err
	}
	live, err := s.running(ctx, d, root, old)
	if err != nil {
		return err
	}
	s.Pending = &transaction{Target: v, Running: live, Fingerprint: fingerprint(d)}
	if err = s.save(root); err != nil {
		return err
	}
	if live {
		err = s.stop(ctx, d, root, old)
	}
	if err == nil && backup != nil {
		err = backup()
	}
	if err == nil {
		err = point(root, old, v)
	}
	if err == nil && live {
		err = s.start(ctx, d, root, v)
	}
	if err == nil {
		next := *s
		next.Pending = nil
		next.History = append([]string{v}, slices.DeleteFunc(slices.Clone(s.History), func(item string) bool { return item == v })...)
		if err = next.save(root); err == nil {
			*s = next
			return nil
		}
	}
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return errors.Join(err, s.recover(recovery, d, root, bin))
}

func (s *state) recover(ctx context.Context, d Daemon, root, bin string) (err error) {
	old, p := s.History[0], s.Pending
	defer func() {
		if err != nil {
			err = fmt.Errorf("cannot recover %s and %s: %w", filepath.Join(root, old), filepath.Join(root, p.Target), err)
		}
	}()
	current, err := s.current(root)
	if err != nil {
		return err
	}
	if err = s.verify(root, old); err != nil {
		return err
	}
	// The first install already published a complete tree. Finish creating
	// missing command links. For updates, undo any unconfirmed switch.
	initial := p.Target == old && !p.Running
	if err = checkLinks(root, bin, initial, initial); err != nil {
		return err
	}
	if !initial {
		if err = compatible(ctx, d, root, old); err != nil {
			return err
		}
		if p.Fingerprint != fingerprint(d) {
			return errors.New("restore the original daemon configuration before retrying")
		}
		live, err := s.running(ctx, d, root, current)
		if err != nil {
			return err
		}
		if live && !p.Running {
			return errors.New("stop the unexpected daemon manually")
		}
		if current != old {
			if live {
				if err = s.stop(ctx, d, root, current); err != nil {
					return err
				}
				live = false
			}
			if err = point(root, current, old); err != nil {
				return err
			}
		}
		if p.Running && !live {
			if err = s.start(ctx, d, root, old); err != nil {
				return err
			}
		}
	}
	s.Pending = nil
	return s.save(root)
}

// Source builds are staged beside the installation, never over a running executable.
func (s state) prepareBuild(root, v, dir string) error {
	sum, err := digest(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(root, v)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if s.Checks[v] != sum {
			return fmt.Errorf("different payload already stored for %s", v)
		}
		return s.verify(root, v)
	}
	s.Checks[v] = sum
	if err = s.save(root); err != nil {
		return err
	}
	return os.Rename(dir, path)
}
