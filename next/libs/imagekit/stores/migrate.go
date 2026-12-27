package stores

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/google/uuid"
)

// ImportLegacy copies the original default registry once. Leave the old
// installation intact for TBOX_HOME and prefer existing shared Store names.
func (r Registry) ImportLegacy(home string) error {
	old := Registry{Home: paths.Home(filepath.Join(home, ".tbox"))}
	if _, err := os.Lstat(old.file()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	marker := filepath.Join(string(r.Home), ".tbox-stores-imported")
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	unlock, err := r.Lock(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	list, err := r.load()
	if err != nil {
		return err
	}
	// Give a pre-existing daemon catalog first choice of Store names.
	if list == nil {
		if _, err := os.Lstat(filepath.Join(string(r.Home), "stores.db")); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	src, err := os.Stat(string(old.Home))
	if err != nil {
		return err
	}
	dest, err := os.Stat(string(r.Home))
	if err != nil || os.SameFile(src, dest) {
		return err
	}
	release, err := old.Lock(context.Background())
	if err != nil {
		return err
	}
	defer release()
	legacy, err := old.List()
	if err != nil {
		return err
	}
	var copied []string
	defer func() {
		for _, dir := range copied {
			_ = r.removeOwn(dir)
		}
	}()
	for _, s := range legacy {
		if !ValidName(s.Name) {
			return fmt.Errorf("invalid legacy Store %q", s.Name)
		}
		if find(list, s.Name) >= 0 {
			continue
		}
		if s.Kind == KindGit || s.Kind == KindURL {
			if _, err := os.Lstat(r.Root(s)); err == nil {
				continue
			}
			if err := copyStore(old.Root(s), r.Root(s)); err != nil {
				return fmt.Errorf("import Store %s: %w", s.Name, err)
			}
			copied = append(copied, r.Root(s))
		}
		s.ID = "store_" + uuid.NewString()
		list = append(list, s)
	}
	if err := r.Save(list); err != nil {
		return err
	}
	copied = nil
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}

func copyStore(source, dest string) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	for _, p := range []string{source, parent} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a real directory", p)
		}
	}
	stage, err := os.MkdirTemp(parent, ".import-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.CopyFS(stage, os.DirFS(source)); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}
