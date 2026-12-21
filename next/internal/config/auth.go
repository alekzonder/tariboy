package config

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

func authFlags(f *flag.FlagSet, c *Config) {
	f.StringVar(&c.Mode, "access-mode", c.Mode, "operator access (local or secure)")
	f.StringVar(&c.AdminListen, "admin-listen", c.AdminListen, "root HTTP address (127.0.0.1:PORT)")
	f.BoolVar(&c.AuthRecovery, "auth-recovery", false, "serve only local root certificate recovery")
	a := &c.Auth
	f.StringVar(&a.ServerNames, "server-names", a.ServerNames, "comma-separated server certificate DNS names and IP addresses")
	f.StringVar(&a.ServerCert, "server-cert", a.ServerCert, "absolute path to server PEM chain")
	f.StringVar(&a.ServerKey, "server-key", a.ServerKey, "absolute path to server PEM key")
	f.StringVar(&a.ClientCA, "client-ca", a.ClientCA, "additional client CA PEM file")
	f.DurationVar(&a.Idle, "session-idle", a.Idle, "session idle timeout (default 168h)")
	f.DurationVar(&a.Absolute, "session-absolute", a.Absolute, "maximum session lifetime (default 720h)")
	f.DurationVar(&a.CALife, "ca-life", a.CALife, "generated authority lifetime")
	f.DurationVar(&a.ServerLife, "server-life", a.ServerLife, "server certificate lifetime")
	f.DurationVar(&a.ClientLife, "client-life", a.ClientLife, "client certificate lifetime")
}

func (c Config) access() error {
	if c.Mode == "secure" {
		return c.secure()
	}
	if c.AuthRecovery || c.AdminListen != "" || c.Auth != (authkit.Options{}) {
		return errors.New("authentication settings require secure mode")
	}
	if err := c.CheckBase(); err != nil {
		return err
	}
	addr, err := netip.ParseAddrPort(c.Listen)
	switch c.Mode {
	case "":
		if c.Listen == "" {
			return nil
		}
		if err != nil || !addr.Addr().IsLoopback() {
			return errors.New("listen address must be a loopback IP and port")
		}
		if c.TokenFile == "" {
			return errors.New("TCP requires --token-file")
		}
	case "local":
		if c.TokenFile != "" || err != nil || addr.Addr().String() != "127.0.0.1" || addr.Port() == 0 {
			return errors.New("local mode requires 127.0.0.1:PORT without a token file")
		}
	default:
		return errors.New("expected local or secure access mode")
	}
	return nil
}

func (c Config) secure() error {
	pub, e := netip.ParseAddrPort(c.Listen)
	admin, err := netip.ParseAddrPort(c.AdminListen)
	if e != nil || err != nil || admin.Addr().String() != "127.0.0.1" || pub.Port() == 0 || admin.Port() == 0 || admin.Port() == pub.Port() {
		return errors.New("secure mode requires IP:PORT and a different admin port on 127.0.0.1")
	}
	a := c.Auth
	if c.TokenFile != "" || (a.ServerCert == "") != (a.ServerKey == "") || a.Idle < 0 || a.Absolute < 0 || a.CALife < 0 || a.ServerLife < 0 || a.ClientLife < 0 {
		return errors.New("invalid secure mode token, TLS pair or duration")
	}
	for _, p := range []string{a.ServerCert, a.ServerKey, a.ClientCA} {
		if p != "" && !filepath.IsAbs(p) {
			return errors.New("TLS paths must be absolute")
		}
	}
	return nil
}

// CheckBase runs again under the runtime lock to exclude a racing auth init.
func (c Config) CheckBase() error {
	if c.Mode == "secure" {
		return nil
	}
	_, err := os.Lstat(filepath.Join(c.BaseDir, "auth"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("initialized base requires secure mode")
}

func LockBase(base string) (*os.File, error) {
	if err := paths.EnsureFormat(base); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(base, "core.db.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("stop daemon before changing authentication: %w", err)
	}
	return f, nil
}
