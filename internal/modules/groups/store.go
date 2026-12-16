package groups

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	p "github.com/alekzonder/tariboy/internal/groupproto"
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

func load(dir string) (*state, error) {
	path := filepath.Join(dir, filename)
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return &state{map[string]p.Member{}, map[string]assignment{}}, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, invalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s state
	if err := decode(data, &s); err != nil {
		return nil, err
	}
	return &s, s.validate()
}

func save(dir string, s *state) error {
	f, err := os.CreateTemp(dir, ".groups-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, filename))
}

func ensureDir(dir string) error {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return os.Mkdir(dir, 0700)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return invalid
	}
	return nil
}

func ensureShared(root, name string) error {
	dir := filepath.Join(root, name)
	if err := ensureDir(dir); err != nil {
		return err
	}
	return ensureDir(filepath.Join(dir, "shared"))
}

func rename(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return conflict
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(from, to)
}

func (m *store) checkDirs() error {
	root := filepath.Join(m.dir, "volumes")
	if err := ensureDir(root); err != nil {
		return err
	}
	for name := range m.current.Leads {
		if err := ensureShared(root, name); err != nil {
			return err
		}
	}
	return nil
}

func (m *store) commit(next *state, request any) error {
	if err := m.checkDirs(); err != nil {
		return err
	}
	root := filepath.Join(m.dir, "volumes")
	if r, ok := request.(p.Rename); ok {
		from, to := filepath.Join(root, r.Name), filepath.Join(root, r.NewName)
		if err := rename(from, to); err != nil {
			return err
		}
		if err := save(m.dir, next); err != nil {
			return errors.Join(err, rename(to, from))
		}
	} else {
		for name := range next.Leads {
			if _, ok := m.current.Leads[name]; !ok {
				if err := ensureShared(root, name); err != nil {
					return err
				}
			}
		}
		if err := save(m.dir, next); err != nil {
			return err
		}
	}
	m.current = next
	if r, ok := request.(p.Remove); ok && r.Volumes {
		return os.RemoveAll(filepath.Join(root, r.Name))
	}
	return nil
}
