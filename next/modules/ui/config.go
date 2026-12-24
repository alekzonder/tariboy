package main

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/moduleproto/moduleconfig"
)

type Config struct {
	Listen        string  `yaml:"listen" json:"-"`
	DefaultServer *Server `yaml:"default_server" json:"default_server,omitempty"`
}

type Server struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Mode string `json:"mode"`
}

func loadConfig() (Config, error) {
	cfg, err := moduleconfig.Load(Config{})
	if err != nil {
		return cfg, err
	}
	if cfg.DefaultServer != nil && cfg.DefaultServer.URL == "" {
		cfg.DefaultServer = nil
	}
	return cfg, cfg.validate()
}

func (cfg Config) validate() error {
	addr, err := netip.ParseAddrPort(cfg.Listen)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return errors.New("listen requires a loopback address and valid port")
	}
	if s := cfg.DefaultServer; s != nil && !s.valid() {
		return errors.New("invalid default_server name, mode or URL")
	}
	return nil
}

func (s Server) valid() bool {
	u, err := url.Parse(s.URL)
	if err != nil || strings.TrimSpace(s.Name) == "" || u.User != nil || u.Hostname() == "" || (u.Path != "" && u.Path != "/") ||
		strings.ContainsAny(s.URL, "?#%") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	if s.Mode == "secure" {
		return u.Scheme == "https"
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return s.Mode == "local" && u.Scheme == "http" && (ip.IsLoopback() || u.Hostname() == "localhost")
}
