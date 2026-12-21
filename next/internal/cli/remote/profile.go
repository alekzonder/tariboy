package remote

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
)

type profile struct {
	URL, Session  string
	Cert, Key, CA []byte
}

var validName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$")

func named(name string) bool { return validName.MatchString(name) && name != "root" && name != "local" }

func private(path string, dir bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&077 != 0 || info.IsDir() != dir || !dir && (!info.Mode().IsRegular() || stat.Nlink != 1) {
		return errors.New("unsafe profile file")
	}
	return nil
}

func readFile(path string, secret bool) ([]byte, error) {
	if secret {
		if err := private(path, false); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return nil, errors.New("cannot read credentials")
	}
	return b, nil
}

func profileDir(create bool) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "tariboy-next-contexts")
	if create {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	return dir, private(dir, true)
}

func selected() (string, error) {
	dir, err := profileDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return "local", nil
	}
	if err != nil {
		return "", err
	}
	b, err := readFile(filepath.Join(dir, ".active"), true)
	if errors.Is(err, os.ErrNotExist) {
		return "local", nil
	}
	if err != nil || !validName.Match(b) {
		return "", errors.New("invalid selection")
	}
	return string(b), nil
}

func load(name string) (profile, error) {
	var p profile
	dir, err := profileDir(false)
	if err != nil || !named(name) {
		return p, errors.New("unknown profile")
	}
	path := filepath.Join(dir, name)
	if err = private(path, true); err != nil {
		return p, err
	}
	b, err := readFile(filepath.Join(path, "profile.json"), true)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p)
	return p, err
}

func write(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), path)
}

func (p profile) save(dir, name string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return write(filepath.Join(dir, name, "profile.json"), b)
}

func (p profile) tlsConfig() (*tls.Config, error) {
	u, err := url.Parse(p.URL)
	if err != nil || u.Hostname() == "" || p.URL != "https://"+u.Host {
		return nil, errors.New("expected HTTPS origin")
	}
	pair, err := tls.X509KeyPair(p.Cert, p.Key)
	if err != nil {
		return nil, err
	}
	conf := &tls.Config{Certificates: []tls.Certificate{pair}}
	if len(p.CA) > 0 {
		conf.RootCAs = x509.NewCertPool()
		if !conf.RootCAs.AppendCertsFromPEM(p.CA) {
			return nil, errors.New("invalid server CA")
		}
	}
	return conf, nil
}

func fromFiles(endpoint, cert, key, ca string) (profile, error) {
	p := profile{URL: endpoint}
	var err error
	if p.Cert, err = readFile(cert, false); err != nil {
		return p, err
	}
	if p.Key, err = readFile(key, true); err != nil {
		return p, err
	}
	if ca != "" {
		if p.CA, err = readFile(ca, false); err != nil || len(p.CA) == 0 {
			return p, errors.New("missing server CA")
		}
	}
	return p, nil
}

func Target(flag string, local bool) (string, error) {
	name := flag
	if name == "" {
		name = os.Getenv("TARIBOY_CONTEXT")
	}
	direct, legacy := os.Getenv("TARIBOY_URL") != "", os.Getenv("TARIBOY_RPC_URL") != ""
	conflict := dk.New("context_conflict", "Conflicting or incomplete target settings")
	if !direct && (os.Getenv("TARIBOY_CLIENT_KEY") != "" || os.Getenv("TARIBOY_CLIENT_CERT") != "" || os.Getenv("TARIBOY_CA_CERT") != "") {
		return "", conflict
	}
	if direct || legacy {
		if local || name != "" || direct && legacy {
			return "", conflict
		}
		if direct {
			return "@direct", nil
		}
		return "local", nil
	}
	if local {
		if name != "" && name != "local" && name != "root" {
			return "", conflict
		}
		return name, nil
	}
	if name == "" {
		var err error
		name, err = selected()
		if err != nil {
			return "", err
		}
	}
	if !validName.MatchString(name) {
		return "", conflict
	}
	return name, nil
}

func lockProfiles() (*os.File, error) {
	dir, err := profileDir(true)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func ContextCommand(action, flag string, params map[string]any) (any, error) {
	s := func(key string) string { v, _ := params[key].(string); return v }
	name := s("name")
	if action == "context.show" && name == "" {
		var err error
		name, err = Target(flag, false)
		if err != nil {
			return nil, err
		}
	}
	if action == "context.show" || action == "context.list" {
		return describeContext(action, name)
	}
	lock, err := lockProfiles()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	dir := lock.Name()
	if action == "context.use" {
		if _, err = describeContext("context.show", name); err != nil {
			return nil, err
		}
		return name, write(filepath.Join(dir, ".active"), []byte(name))
	}
	if !named(name) {
		return nil, errors.New("invalid context name")
	}
	path := filepath.Join(dir, name)
	if action == "context.delete" {
		if err = private(path, true); err != nil {
			return nil, err
		}
		active, e := selected()
		if e != nil {
			return nil, e
		}
		if active == name {
			if e = os.Remove(filepath.Join(dir, ".active")); e != nil {
				return nil, e
			}
		}
		return "Deleted local context only. Log out before deleting to revoke the session.", os.RemoveAll(path)
	}
	p, err := fromFiles(s("url"), s("client_cert"), s("client_key"), s("ca_cert"))
	if err != nil {
		return nil, err
	}
	if action == "context.replace" {
		old, e := load(name)
		if e != nil {
			return nil, e
		}
		p.URL, p.CA, p.Session = old.URL, old.CA, old.Session
	}
	if _, err = p.tlsConfig(); err != nil {
		return nil, err
	}
	if action == "context.add" {
		if err = os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	return name, p.save(dir, name)
}

func describeContext(action, name string) (any, error) {
	if action == "context.list" {
		names := []string{"local", "root"}
		dir, err := profileDir(false)
		if errors.Is(err, os.ErrNotExist) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() && named(e.Name()) {
				names = append(names, e.Name())
			}
		}
		return names, err
	}
	result := map[string]string{"name": name}
	if name != "local" && name != "root" {
		p, err := load(name)
		if err != nil {
			return nil, err
		}
		if _, err = p.tlsConfig(); err != nil {
			return nil, err
		}
		result["url"] = p.URL
	}
	return result, nil
}
