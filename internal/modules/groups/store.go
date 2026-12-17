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

func removing(name string) string { return filepath.Join(".removing", name) }

var cleanupFailed = modkit.Error{Status: 409, Code: "volume_cleanup_failed", Msg: "Group removed, volume cleanup pending. Check permissions under .removing/<name> and retry removal with --volumes."}

func (m *store) pending(name string) (bool, error) {
	fi, err := m.root.Lstat(removing(name))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.IsDir() {
		return false, invalid
	}
	return true, nil
}

func (m *store) retryCleanup(name string) (bool, error) {
	if _, exists := m.current.Leads[name]; exists || !api.ValidAgentName(name) {
		return false, nil
	}
	staged, err := m.pending(name)
	if err != nil || !staged {
		return false, err
	}
	return true, m.cleanup(name)
}

func (m *store) cleanup(name string) error {
	if err := m.root.RemoveAll(removing(name)); err != nil {
		return errors.Join(err, cleanupFailed)
	}
	return nil
}

// While the group is published, a staged deletion must be rolled back.
func (m *store) restoreVolume(name string) error {
	if _, err := m.root.Lstat(volume(name)); err == nil {
		return conflict
	} else if !os.IsNotExist(err) {
		return err
	}
	return m.root.Rename(removing(name), volume(name))
}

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
	if err := ensureDir(m.root, ".removing"); err != nil {
		return err
	}
	if err := m.recoverRename(); err != nil {
		return err
	}
	for name := range m.current.Leads {
		if staged, err := m.pending(name); err != nil {
			return err
		} else if staged {
			if err := m.restoreVolume(name); err != nil {
				return err
			}
		}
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
	tmp, err := stage(m.root, next)
	if err != nil {
		return err
	}
	defer m.root.Remove(tmp)
	for name := range next.Leads {
		if _, ok := m.current.Leads[name]; ok {
			continue
		}
		if staged, err := m.pending(name); err != nil {
			return err
		} else if staged {
			return cleanupFailed
		}
		if r, ok := request.(p.Rename); ok {
			if err := m.rename(r); err != nil {
				return err
			}
		} else if err := ensureShared(m.root, name); err != nil {
			return err
		}
	}
	removal, ok := request.(p.Remove)
	drop := ok && removal.Volumes
	if drop {
		if err := m.root.Rename(volume(removal.Name), removing(removal.Name)); err != nil {
			return err
		}
	}
	if err := m.root.Rename(tmp, filename); err != nil {
		if drop {
			return errors.Join(err, m.restoreVolume(removal.Name))
		}
		return errors.Join(err, m.recoverRename())
	}
	m.current = next
	if drop {
		return m.cleanup(removal.Name)
	}
	if _, ok := request.(p.Rename); ok {
		return m.root.Remove(intent)
	}
	return nil
}
