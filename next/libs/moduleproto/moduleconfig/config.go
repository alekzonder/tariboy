// Package moduleconfig shares validated, private module settings between a
// provider and the offline operator CLI.
package moduleconfig

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"go.yaml.in/yaml/v4"
)

const filename = "config.yaml"

// Load reads the calling provider's settings and fills missing fields from its
// installed schema. Use YAML tags on defaults to match the declared names.
func Load[T any](defaults T) (T, error) {
	dir := os.Getenv("TARIBOY_MODULE_DATA_DIR")
	if !filepath.IsAbs(dir) || filepath.Base(dir) != "data" {
		return defaults, errors.New("invalid TARIBOY_MODULE_DATA_DIR")
	}
	parent, err := moduleproto.OpenPackageRoot(filepath.Dir(dir))
	if err != nil {
		return defaults, err
	}
	defer parent.Close()
	assets, err := subdir(parent, "package", "assets", "config")
	if err != nil {
		return defaults, err
	}
	defer assets.Close()
	schema, err := readFile(assets, "schema.json")
	if err != nil {
		return defaults, err
	}
	f, err := openData(parent, schema)
	if err != nil {
		return defaults, err
	}
	defer f.Close()
	values, err := f.values()
	if err != nil {
		return defaults, err
	}
	raw, err := yaml.Marshal(values)
	if err != nil {
		return defaults, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if dec.Decode(&defaults) != nil {
		return defaults, errors.New("config.yaml: incompatible Go settings type")
	}
	return defaults, nil
}

type File struct {
	data   *os.Root
	schema field
}

// Open uses a verified schema from the installed package, even when disabled.
func Open(base, name string, schema []byte) (*File, error) {
	if !filepath.IsAbs(base) || !moduleproto.ValidName(name) {
		return nil, errors.New("invalid module location")
	}
	root, err := moduleproto.OpenPackageRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := subdir(root, "modules", name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return openData(dir, schema)
}

func openData(parent *os.Root, raw []byte) (*File, error) {
	schema, err := parseSchema(raw)
	if err != nil {
		return nil, err
	}
	if err = parent.Mkdir("data", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	data, err := subdir(parent, "data")
	if err != nil {
		return nil, err
	}
	return &File{data, schema}, nil
}

func (f *File) Close() error { return f.data.Close() }

func subdir(parent *os.Root, names ...string) (*os.Root, error) {
	name := names[0]
	info, err := parent.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("invalid module directory %s", name)
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := child.Stat(".")
	if err != nil || !os.SameFile(info, after) {
		child.Close()
		return nil, errors.New("module directory changed")
	}
	if len(names) == 1 {
		return child, nil
	}
	defer child.Close()
	return subdir(child, names[1:]...)
}

func readFile(dir *os.Root, name string) ([]byte, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected regular file", name)
	}
	file, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(info, after) {
		return nil, fmt.Errorf("%s: file changed", name)
	}
	return io.ReadAll(file)
}

func (f *File) read() ([]byte, error) {
	raw, err := readFile(f.data, filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return raw, err
}

func (f *File) values() (map[string]any, error) {
	raw, err := f.read()
	if err != nil {
		return nil, err
	}
	obj, err := parseYAML(raw)
	if err != nil {
		return nil, err
	}
	return f.schema.object("config", obj)
}

// Get returns the effective configuration with secrets hidden.
func (f *File) Get() (map[string]any, error) {
	values, err := f.values()
	if err != nil {
		return nil, err
	}
	f.schema.secrets(values, nil)
	return values, nil
}

const redacted = "[redacted]"

// A nil original masks values for display. Otherwise repair the editor's
// omissions, including a secret whose entire parent object was omitted.
func (f field) secrets(obj, original map[string]any) {
	for key, child := range f.Properties {
		value, present := obj[key]
		if child.Secret {
			switch {
			case original == nil:
				obj[key] = redacted
			case !present || value == redacted:
				if old, ok := original[key]; ok {
					obj[key] = old
				} else {
					delete(obj, key)
				}
			}
			continue
		}
		if child.Type != "object" {
			continue
		}
		if !present {
			obj[key] = map[string]any{}
		}
		nested, ok := obj[key].(map[string]any)
		if !ok {
			continue
		}
		old, _ := original[key].(map[string]any)
		if original != nil && old == nil {
			old = map[string]any{}
		}
		child.secrets(nested, old)
	}
}

// Set changes one non-secret scalar by its dotted path.
func (f *File) Set(key, raw string) error {
	obj, err := f.values()
	if err != nil {
		return err
	}
	scope, schema := obj, f.schema
	parts := strings.Split(key, ".")
	for i, k := range parts {
		child, ok := schema.Properties[k]
		if !ok {
			return fmt.Errorf("config.%s: unknown key", key)
		}
		if child.Secret {
			return fmt.Errorf("config.%s: use edit for secrets", key)
		}
		if i == len(parts)-1 {
			value, err := child.parseValue(key, raw)
			if err != nil {
				return err
			}
			scope[k] = value
			return f.save(obj)
		}
		scope, _ = scope[k].(map[string]any)
		schema = child
	}
	return errors.New("invalid key")
}

// Edit gives the editor a private redacted copy, never the active file.
func (f *File) Edit(editor func(string) error) error {
	before, err := f.read()
	if err != nil {
		return err
	}
	original, parseErr := parseYAML(before)
	if parseErr != nil {
		original = map[string]any{}
	}
	draft, validateErr := f.schema.object("config", original)
	if validateErr != nil {
		draft, _ = f.schema.object("config", nil)
	}
	f.schema.secrets(draft, nil)
	raw, err := yaml.Marshal(draft)
	if err != nil {
		return err
	}
	if parseErr != nil || validateErr != nil {
		raw = append([]byte("# Invalid config.yaml. Saving changes replaces it with these settings. Re-enter secrets.\n"), raw...)
	}
	tmp, err := f.temp(raw)
	if err != nil {
		return err
	}
	defer f.data.Remove(tmp)
	if err := editor(filepath.Join(f.data.Name(), tmp)); err != nil {
		return err
	}
	edited, err := readFile(f.data, tmp)
	if err != nil {
		return err
	}
	if bytes.Equal(raw, edited) {
		return errors.New("config.yaml: no changes")
	}
	obj, err := parseYAML(edited)
	if err != nil {
		return err
	}
	f.schema.secrets(obj, original)
	current, err := f.read()
	if err != nil {
		return err
	}
	if !bytes.Equal(before, current) {
		return errors.New("config.yaml changed during edit")
	}
	return f.save(obj)
}

func (f *File) save(obj map[string]any) error {
	if _, err := f.schema.object("config", obj); err != nil {
		return err
	}
	raw, err := yaml.Marshal(obj)
	if err != nil {
		return err
	}
	tmp, err := f.temp(raw)
	if err != nil {
		return err
	}
	defer f.data.Remove(tmp)
	return f.data.Rename(tmp, filename)
}

func (f *File) temp(raw []byte) (string, error) {
	tmp := ".config-" + rand.Text() + ".yaml"
	file, err := f.data.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, err = file.Write(raw)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		f.data.Remove(tmp)
		return "", err
	}
	return tmp, nil
}
