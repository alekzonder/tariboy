package groups

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	p "github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

const filename = "groups.json"

func decode(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}

func checkRoot(root *os.Root) error {
	actual, err := os.Lstat(root.Name())
	if err != nil {
		return err
	}
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !actual.IsDir() || !os.SameFile(opened, actual) {
		return invalid
	}
	return nil
}

func read(root *os.Root, name string, out any) error {
	fi, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return invalid
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	return decode(data, out)
}

func load(root *os.Root) (*state, error) {
	var s state
	err := read(root, filename, &s)
	if os.IsNotExist(err) {
		return &state{map[string]p.Member{}, map[string]assignment{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, s.validate()
}

// Stage private metadata before touching shared files.
func stage(root *os.Root, value any) (string, error) {
	path := ".groups-" + rand.Text()
	f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, root.Remove(path))
	}
	return path, nil
}

func ensureDir(root *os.Root, dir string) error {
	fi, err := root.Lstat(dir)
	if os.IsNotExist(err) {
		return root.Mkdir(dir, 0700)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return invalid
	}
	return nil
}

func volume(name string) string { return filepath.Join("volumes", name) }

func ensureShared(root *os.Root, name string) error {
	if err := ensureDir(root, volume(name)); err != nil {
		return err
	}
	return ensureDir(root, filepath.Join(volume(name), "shared"))
}

const intent = "rename.json"

// The published metadata determines which name owns the moved files.
func (m *store) recoverRename() error {
	var r p.Rename
	if err := read(m.root, intent, &r); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if !api.ValidAgentName(r.Name) || !api.ValidAgentName(r.NewName) {
		return invalid
	}
	_, old := m.current.Leads[r.Name]
	_, newGroup := m.current.Leads[r.NewName]
	if old == newGroup {
		return invalid
	}
	want, other := volume(r.Name), volume(r.NewName)
	if newGroup {
		want, other = other, want
	}
	fi, err := m.root.Lstat(want)
	if os.IsNotExist(err) {
		source, err := m.root.Lstat(other)
		if err != nil {
			return err
		}
		if !source.IsDir() {
			return invalid
		}
		if err := m.root.Rename(other, want); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !fi.IsDir() {
		return invalid
	} else if _, err := m.root.Lstat(other); err == nil {
		return conflict
	} else if !os.IsNotExist(err) {
		return err
	}
	return m.root.Remove(intent)
}

func (m *store) checkDirs() error {
	if err := checkRoot(m.root); err != nil {
		return err
	}
	if err := ensureDir(m.root, "volumes"); err != nil {
		return err
	}
	if err := m.recoverRename(); err != nil {
		return err
	}
	for name := range m.current.Leads {
		if err := ensureShared(m.root, name); err != nil {
			return err
		}
	}
	return nil
}

func (m *store) rename(r p.Rename) error {
	to := volume(r.NewName)
	if _, err := m.root.Lstat(to); err == nil {
		return conflict
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := stage(m.root, r)
	if err != nil {
		return err
	}
	defer m.root.Remove(tmp)
	if err := m.root.Rename(tmp, intent); err != nil {
		return err
	}
	if err := m.root.Rename(volume(r.Name), to); err != nil {
		return errors.Join(err, m.root.Remove(intent))
	}
	return nil
}

func (m *store) commit(next *state, request any) error {
	if err := m.checkDirs(); err != nil {
		return err
	}
	tmp, err := stage(m.root, next)
	if err != nil {
		return err
	}
	defer m.root.Remove(tmp)
	switch r := request.(type) {
	case p.Rename:
		if err := m.rename(r); err != nil {
			return err
		}
	case p.Remove:
		if r.Volumes {
			if err := m.root.RemoveAll(volume(r.Name)); err != nil {
				return errors.Join(err, modkit.Error{Status: 409, Code: "volume_cleanup_failed", Msg: "Group retained after partial volume cleanup. Check file permissions and retry removal with --volumes."})
			}
		}
	default:
		for name := range next.Leads {
			if _, ok := m.current.Leads[name]; !ok {
				if err := ensureShared(m.root, name); err != nil {
					return err
				}
			}
		}
	}
	if err := m.root.Rename(tmp, filename); err != nil {
		return errors.Join(err, m.recoverRename())
	}
	m.current = next
	if _, ok := request.(p.Rename); ok {
		return m.root.Remove(intent)
	}
	return nil
}
