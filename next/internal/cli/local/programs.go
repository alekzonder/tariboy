package local

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func Program(command string, p map[string]any, machine bool, out io.Writer) error {
	name := p["name"].(string)
	if !moduleproto.ValidProgramName(name) {
		return errors.New("invalid program name")
	}
	unlock, err := install.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	link := filepath.Join(home, ".local/bin", name)
	owner, previous, err := moduleproto.LinkedProgram(home, link)
	if command == "module.unlink" {
		if err != nil {
			return err
		}
		if err = os.Remove(link); err == nil {
			err = os.Remove(previous)
		}
	} else {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		err = linkProgram(home, p["path"].(string), link, owner, previous)
	}
	if err != nil {
		return err
	}
	return output.New(out, machine, false, nil).Encode(map[string]string{"path": link})
}

func linkProgram(home, path, link, owner, previous string) error {
	m, err := moduleproto.ReadPackage(path, nil)
	if err != nil {
		return err
	}
	name := filepath.Base(link)
	if !slices.ContainsFunc(m.Programs, func(p moduleproto.Program) bool { return p.Name == name }) {
		return fmt.Errorf("undeclared program %q", name)
	}
	if owner != "" && owner != m.Name {
		return fmt.Errorf("program belongs to %s", owner)
	}
	dir := moduleproto.ProgramDir(home, m.Name)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("expected a private directory at %s", dir)
	}
	if err = os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".link-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, name)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	hash, err := moduleproto.CopyExecutable(filepath.Join(path, name), f)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	got, err := moduleproto.CopyExecutable(tmp, io.Discard)
	if err != nil || !bytes.Equal(got, hash) {
		return errors.New("module program copy verification failed")
	}
	target := filepath.Join(dir, fmt.Sprintf("%s-%x", name, hash))
	if target == previous {
		return nil
	}
	created := false
	if err = os.Link(tmp, target); err == nil {
		created = true
	} else if errors.Is(err, os.ErrExist) {
		// A crash between linking the verified copy and publishing it leaves this target.
		got, readErr := moduleproto.CopyExecutable(target, io.Discard)
		if readErr != nil || !bytes.Equal(got, hash) {
			return errors.New("unverified local program target")
		}
	} else {
		return err
	}
	if err = publishLink(link, target, previous, stage); err != nil {
		if created {
			return errors.Join(err, os.Remove(target))
		}
		return err
	}
	if previous != "" {
		return os.Remove(previous)
	}
	return nil
}

func publishLink(link, target, previous, stage string) error {
	if previous == "" {
		return os.Symlink(target, link)
	}
	next := filepath.Join(stage, ".next")
	if err := os.Symlink(target, next); err != nil {
		return err
	}
	if current, err := os.Readlink(link); err != nil || current != previous {
		return errors.New("module link changed")
	}
	return os.Rename(next, link)
}
